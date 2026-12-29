package host

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Keep the latest 64 KiB even if no console clients are attached.
type console struct {
	mu   sync.Mutex
	data []byte
}

func (c *console) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = append(c.data, p...)
	if len(c.data) > 65536 {
		c.data = c.data[len(c.data)-65536:]
	}
	return len(p), nil
}
func (c *console) String() string { c.mu.Lock(); defer c.mu.Unlock(); return string(c.data) }

type port struct {
	conn    net.Conn
	segment string
	rx, tx  atomic.Uint64
}
type bridge struct {
	mu    sync.Mutex
	ports map[*port]bool
}

func (b *bridge) attach(segment string) (*port, *os.File, error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	host := os.NewFile(uintptr(fds[0]), "switch")
	guest := os.NewFile(uintptr(fds[1]), "nic")
	conn, err := net.FileConn(host)
	host.Close()
	if err != nil {
		guest.Close()
		return nil, nil, err
	}
	p := &port{conn: conn, segment: segment}
	b.mu.Lock()
	if b.ports == nil {
		b.ports = map[*port]bool{}
	}
	b.ports[p] = true
	b.mu.Unlock()
	go b.forward(p)
	return p, guest, nil
}
func (b *bridge) forward(p *port) {
	buf := make([]byte, 1536)
	for {
		n, err := p.conn.Read(buf)
		if err != nil {
			return
		}
		p.tx.Add(uint64(n))
		b.mu.Lock()
		var peers []*port
		for q := range b.ports {
			if q != p && q.segment == p.segment {
				peers = append(peers, q)
			}
		}
		b.mu.Unlock()
		for _, q := range peers {
			q.conn.SetWriteDeadline(time.Now().Add(time.Millisecond))
			if sent, err := q.conn.Write(buf[:n]); err == nil {
				q.rx.Add(uint64(sent))
			}
		}
	}
}
func (b *bridge) detach(p *port) {
	b.mu.Lock()
	delete(b.ports, p)
	b.mu.Unlock()
	p.conn.Close()
}

type process struct {
	cmd     *exec.Cmd
	control net.Conn
	input   chan string
	done    chan struct{}
	port    *port
	err     error
}

func (p *process) pump(w io.WriteCloser) {
	defer w.Close()
	for {
		select {
		case s := <-p.input:
			if _, err := io.WriteString(w, s); err != nil {
				return
			}
		case <-p.done:
			return
		}
	}
}
func (d *domain) view() View {
	v := d.View
	if d.proc != nil {
		v.Rx = d.proc.port.rx.Load()
		v.Tx = d.proc.port.tx.Load()
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/schedstat", v.PID))
		fmt.Sscan(string(b), &v.CPU)
	}
	return v
}
func (h *Host) start(d *domain) error {
	if d.proc != nil {
		return errors.New("already active")
	}
	if err := h.checkImage(d.Definition); err != nil {
		return err
	}
	if err := h.checkDisk(d); err != nil {
		return err
	}
	r := h.usage()
	if r.UsedRAM+d.Memory > r.Memory || r.UsedSlots >= r.Slots {
		return errors.New("compute pool full")
	}
	control, child, err := controlPair()
	if err != nil {
		return err
	}
	defer func() {
		if d.proc == nil {
			control.Close()
		}
	}()
	port, fd, err := h.lan.attach(d.Project + "/" + d.Network)
	if err != nil {
		child.Close()
		return err
	}
	defer fd.Close()
	args := []string{"--managed", "--kernel", filepath.Join(h.Images, d.Image), "--memory", fmt.Sprint(d.Memory), "--disk", h.path(d.ID, "disk.raw"), "--net-fd", "3", "--control-fd", "4"}
	if strings.HasSuffix(d.Image, ".linux") {
		args = append(args, "--bootargs", "console=ttyS0 rdinit=/bin/sh")
	}
	cmd := exec.Command(h.Binary, args...)
	cmd.ExtraFiles = []*os.File{fd, child}
	cmd.Env = []string{"LANG=C"}
	cmd.Dir = h.path(d.ID, "")
	cmd.Stdout = &d.log
	cmd.Stderr = &d.log
	stdin, err := cmd.StdinPipe()
	if err != nil {
		child.Close()
		h.lan.detach(port)
		return err
	}
	d.log.mu.Lock()
	d.log.data = nil
	d.log.mu.Unlock()
	d.log.Write([]byte("\n--- boot ---\n"))
	err = cmd.Start()
	// Drop our copy before reading. Otherwise a failed exec or boot never
	// delivers EOF to the host.
	child.Close()
	if err != nil {
		stdin.Close()
		h.lan.detach(port)
		return err
	}
	if err = confirm(control, 'R', 10*time.Second); err != nil {
		stdin.Close()
		cmd.Process.Kill()
		cmd.Wait()
		h.lan.detach(port)
		d.State = "error"
		d.Started = 0
		d.Error = "MinnowVM did not confirm boot (requires 0.2+): " + err.Error()
		return errors.New(d.Error)
	}
	p := &process{cmd: cmd, control: control, port: port, input: make(chan string, 16), done: make(chan struct{})}
	d.proc = p
	d.State = "running"
	d.Started = time.Now().Unix()
	d.PID = cmd.Process.Pid
	d.Error = ""
	go p.pump(stdin)
	go func() {
		p.err = cmd.Wait()
		p.control.Close()
		h.lan.detach(port)
		close(p.done)
		h.mu.Lock()
		defer h.mu.Unlock()
		if d.proc == p {
			d.proc = nil
			d.Started = 0
			d.State = "stopped"
			d.PID = 0
			if p.err != nil {
				d.State = "error"
				d.Error = p.err.Error()
			}
		}
	}()
	return nil
}

func (h *Host) stop(d *domain) error {
	p := d.proc
	if p == nil {
		return errors.New("already stopped")
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	<-p.done
	d.proc = nil
	d.PID = 0
	d.Started = 0
	d.State = "stopped"
	return nil
}
func (h *Host) action(d *domain, action string) error {
	switch action {
	case "start":
		return h.start(d)
	case "stop":
		return h.stop(d)
	case "restart":
		if err := h.stop(d); err != nil {
			return err
		}
		return h.start(d)
	case "snapshot", "restore":
		return h.checkpoint(d, action == "restore")
	case "discard-snapshot":
		return h.discardSnapshot(d)
	case "pause", "resume":
		previous, next, op := "running", "paused", byte('P')
		if action == "resume" {
			previous, next, op = "paused", "running", 'C'
		}
		if d.proc == nil || d.State != previous {
			return errors.New("invalid state transition")
		}
		if err := confirm(d.proc.control, op, 3*time.Second); err != nil {
			if stopErr := h.stop(d); stopErr != nil {
				return errors.Join(err, stopErr)
			}
			d.State = "error"
			d.Error = "lost VM control channel: " + err.Error()
			return errors.New(d.Error)
		}
		d.State = next
		return nil
	default:
		return errors.New("unknown action")
	}
}
func (h *Host) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closing = true
	for _, d := range h.machines {
		if d.proc != nil {
			h.stop(d)
		}
	}
	return h.lock.Close()
}

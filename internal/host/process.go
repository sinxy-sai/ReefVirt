package host

import (
	"crypto/sha256"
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
	guard   *portGuard
	conn    net.Conn
	segment string
	rx, tx  atomic.Uint64
}
type bridge struct {
	fabric *fabric
	mesh   *mesh
	mu     sync.Mutex
	ports  map[*port]bool
}

func (b *bridge) attach(segment string, stream bool, guards ...*portGuard) (*port, *os.File, error) {
	kind := syscall.SOCK_DGRAM
	if stream {
		kind = syscall.SOCK_STREAM
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, kind|syscall.SOCK_CLOEXEC, 0)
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
	if stream {
		conn = &framedConn{Conn: conn}
	}
	p := &port{conn: conn, segment: segment}
	if len(guards) > 0 {
		p.guard = guards[0]
	}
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
	buf := make([]byte, 65536)
	for {
		n, err := p.conn.Read(buf)
		if err != nil {
			return
		}
		if !p.guard.allow(buf[:n], true) {
			continue
		}
		if reply := p.guard.dhcp(buf[:n]); reply != nil {
			p.conn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
			p.conn.Write(reply)
			continue
		}
		p.tx.Add(uint64(n))
		b.deliver(p, p.segment, buf[:n])
		if b.mesh != nil {
			b.mesh.send(p.segment, buf[:n])
		}
		if b.fabric != nil {
			b.fabric.send(p.segment, buf[:n])
		}
	}
}
func (b *bridge) deliver(p *port, segment string, frame []byte) {
	b.mu.Lock()
	var peers []*port
	for q := range b.ports {
		if q != p && q.segment == segment {
			peers = append(peers, q)
		}
	}
	b.mu.Unlock()
	for _, q := range peers {
		if !q.guard.allow(frame, false) {
			continue
		}
		q.conn.SetWriteDeadline(time.Now().Add(time.Millisecond))
		if sent, err := q.conn.Write(frame); err == nil {
			q.rx.Add(uint64(sent))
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
	qmp     *monitor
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
		v.CPU = processCPU(v.PID)
	}
	return v
}
func (h *Host) start(d *domain) error { return h.boot(d, h.path(d.ID, ""), false) }
func (h *Host) boot(d *domain, dir string, incoming bool) error {
	if h.maintenance {
		return errors.New("node in maintenance")
	}
	if d.proc != nil {
		return errors.New("already active")
	}
	if h.unsafeVolumes {
		return errors.New("repair volume metadata before boot")
	}
	if err := h.bootMedia(d.Definition, dir); err != nil {
		return err
	}
	if err := checkDiskAt(d, dir); err != nil {
		return err
	}
	r := h.usage()
	if h.VCPUs > 0 && r.UsedCPU+d.CPUs > h.VCPUs || r.UsedRAM+d.Memory > r.Memory || r.UsedSlots >= r.Slots {
		return errors.New("compute pool full")
	}
	vol := h.attached(d.ID)
	if vol != "" && !h.validVolume(h.volumes[vol]) {
		return errors.New("invalid data volume")
	}
	hardware, err := h.hardwareArgs(d)
	if err != nil {
		return err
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
	guard, err := h.guard(d.Definition)
	if err != nil {
		child.Close()
		return err
	}
	port, fd, err := h.lan.attach(d.Project+"/"+d.Network, d.x86(), guard)
	if err != nil {
		child.Close()
		return err
	}
	defer fd.Close()
	disk := filepath.Join(dir, "disk.raw")
	if incoming {
		// QEMU reopens inactive block devices on cont. Its current directory
		// follows the atomic ownership rename across nodes.
		disk = "/proc/self/cwd/disk.raw"
	}
	args := []string{"--managed", "--memory", fmt.Sprint(d.Memory), "--disk", disk, "--net-fd", "3", "--control-fd", "4"}
	args = append(args, hardware...)
	mediaDir := dir
	if incoming {
		mediaDir = "/proc/self/cwd"
	}
	args = append(args, h.bootArgsAt(d, dir, mediaDir)...)
	if vol != "" && !d.x86() {
		args = append(args, "--data-disk", h.volumePath(vol, "disk.raw"))
	}
	if incoming {
		args = append(args, "--incoming")
	}
	if d.x86() {
		if h.GuestServices {
			args = append(args, "--vnc", filepath.Join(dir, "display.sock"), "--guest-agent", filepath.Join(dir, "qga.sock"))
		}
		accel := h.Accel
		if d.RequireKVM {
			accel = "kvm"
		}
		mac := sha256.Sum256([]byte(d.Project + "/" + d.ID))
		args = append(args, "--arch", "x86_64", "--qemu", h.QEMU, "--cpus", fmt.Sprint(d.CPUs), "--accel", accel, "--mac", fmt.Sprintf("52:54:00:%02x:%02x:%02x", mac[0], mac[1], mac[2]))
	}
	if strings.HasSuffix(d.Image, ".linux") {
		args = append(args, "--bootargs", "console=ttyS0 rdinit=/bin/sh")
	}
	cmd, err := h.prepareCommand(d, dir, args, incoming)
	if err != nil {
		child.Close()
		h.lan.detach(port)
		return err
	}
	cmd.ExtraFiles = []*os.File{fd, child}
	cmd.Env = []string{"LANG=C"}
	cmd.Dir = dir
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
	cleanup, err := h.confinedStart(cmd, d)
	// Drop our copy before reading. Otherwise a failed exec or boot never
	// delivers EOF to the host.
	child.Close()
	if err != nil {
		cleanup()
		stdin.Close()
		h.lan.detach(port)
		return err
	}
	var qmp *monitor
	if d.x86() {
		qmp, d.Accelerator, err = openMonitor(control)
		if err == nil && !incoming {
			if err = h.mountDisks(qmp, d.ID); err == nil {
				err = qmp.forward(d.Ingress, true)
			}
			if err == nil {
				err = qmp.run("cont", nil, nil)
			}
		}
	} else {
		err = confirm(control, 'R', 10*time.Second)
	}
	if err != nil {
		stdin.Close()
		cmd.Process.Kill()
		cmd.Wait()
		cleanup()
		h.lan.detach(port)
		d.State = "error"
		d.Started = 0
		d.Error = "MinnowVM did not confirm boot (requires 0.2+): " + err.Error()
		return errors.New(d.Error)
	}
	p := &process{cmd: cmd, qmp: qmp, control: control, port: port, input: make(chan string, 16), done: make(chan struct{})}
	d.proc = p
	d.State = "running"
	d.Started = time.Now().Unix()
	d.PID = cmd.Process.Pid
	d.Error = ""
	go p.pump(stdin)
	go func() {
		p.err = cmd.Wait()
		cleanup()
		p.control.Close()
		h.lan.detach(port)
		close(p.done)
		h.mu.Lock()
		defer h.mu.Unlock()
		if d.proc == p {
			if time.Now().Unix()-d.Started >= 60 {
				d.failures = 0
			}
			d.proc = nil
			d.Started = 0
			d.State = "stopped"
			d.PID = 0
			if p.err != nil {
				d.State = "error"
				d.Error = p.err.Error()
				h.retry(d, p.err)
			} else if d.Desired {
				h.policy(d, d.AutoRecover, false)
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
	case "enable-recovery", "disable-recovery":
		enable := action == "enable-recovery"
		return h.policy(d, enable, enable && d.proc != nil)
	case "start":
		if err := h.start(d); err != nil {
			return err
		}
		d.failures = 0
		if d.AutoRecover {
			if err := h.policy(d, true, true); err != nil {
				h.stop(d)
				return err
			}
		}
		return nil
	case "eject":
		if d.proc != nil || !strings.HasSuffix(d.Image, ".iso") {
			return errors.New("require stopped installer")
		}
		return os.WriteFile(h.path(d.ID, "ejected"), nil, 0600)
	case "stop":
		if d.Desired {
			if err := h.policy(d, true, false); err != nil {
				return err
			}
			if d.proc == nil {
				d.State = "stopped"
				d.Error = ""
				return nil
			}
		}
		return h.stop(d)
	case "restart":
		if err := h.stop(d); err != nil {
			return err
		}
		return h.action(d, "start")
	case "backup":
		return h.onlineCopy(d, true)
	case "snapshot", "restore":
		if action == "snapshot" && d.proc != nil {
			return h.onlineCopy(d, false)
		}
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
		var err error
		if d.proc.qmp != nil {
			cmd := "stop"
			if op == 'C' {
				cmd = "cont"
			}
			err = d.proc.qmp.run(cmd, nil, nil)
		} else {
			err = confirm(d.proc.control, op, 3*time.Second)
		}
		if err != nil {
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
	if h.lan.mesh != nil {
		h.lan.mesh.close()
	}
	if h.lan.fabric != nil {
		h.lan.fabric.close()
	}
	return h.lock.Close()
}

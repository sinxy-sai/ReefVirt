package host

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The private directory is shared only by mutually trusted agents. Guests
// supply the packet, never its segment tag. Received packets are local-only
// so a fully connected mesh has no forwarding loops.
type fabric struct {
	id, dir, path string
	conn          *net.UnixConn
	done          chan struct{}
	mu            sync.RWMutex
	peers         []*net.UnixAddr
}

func (b *bridge) connect(dir, root string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("use a private 0700 fabric directory")
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(root)))
	path := filepath.Join(dir, digest[:16]+".lan")
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSocket != 0 {
		if err = os.Remove(path); err != nil {
			return err
		}
	}
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path, Net: "unixgram"})
	if err != nil {
		return err
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(dir)))
	f := &fabric{dir: dir, path: path, conn: conn, id: id[:12], done: make(chan struct{})}
	b.fabric = f
	f.discover()
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-f.done:
				return
			case <-ticker.C:
				f.discover()
			}
		}
	}()
	go func() {
		buf := make([]byte, 65536+128)
		for {
			n, _, err := conn.ReadFromUnix(buf)
			if err != nil {
				return
			}
			if n < 3 || int(buf[0])+1 >= n {
				continue
			}
			off := int(buf[0]) + 1
			b.deliver(nil, string(buf[1:off]), buf[off:n])
		}
	}()
	return nil
}
func (f *fabric) discover() {
	var peers []*net.UnixAddr
	entries, _ := os.ReadDir(f.dir)
	for _, entry := range entries {
		if entry.Type()&os.ModeSocket == 0 || !strings.HasSuffix(entry.Name(), ".lan") {
			continue
		}
		path := filepath.Join(f.dir, entry.Name())
		if path != f.path {
			peers = append(peers, &net.UnixAddr{Name: path, Net: "unixgram"})
		}
	}
	f.mu.Lock()
	f.peers = peers
	f.mu.Unlock()
}
func tagged(segment string, frame []byte) []byte {
	pkt := make([]byte, 1+len(segment)+len(frame))
	pkt[0] = byte(len(segment))
	copy(pkt[1:], segment)
	copy(pkt[1+len(segment):], frame)
	return pkt
}
func (f *fabric) send(segment string, frame []byte) {
	f.mu.RLock()
	peers := f.peers
	f.mu.RUnlock()
	if len(peers) == 0 {
		return
	}
	pkt := tagged(segment, frame)
	f.conn.SetWriteDeadline(time.Now().Add(5 * time.Millisecond))
	for _, addr := range peers {
		_, _ = f.conn.WriteToUnix(pkt, addr)
	}
}
func (f *fabric) close() {
	close(f.done)
	f.conn.Close()
	os.Remove(f.path)
}

package host

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"time"
)

// A short-lived rendezvous binds a migration to its initiating TLS peer.
// QEMU sees only local Unix sockets. The shared store carries no RAM stream.
func (h *Host) memory(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("marker")
	peer, ok := h.tunnels.Load(key)
	if !ok || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || !slices.Contains(r.TLS.PeerCertificates[0].DNSNames, peer.(string)) || r.Header.Get("Upgrade") != "reef-memory" || !h.tunnels.CompareAndDelete(key, peer) {
		http.Error(w, "no migration", 403)
		return
	}
	guest, e := net.DialTimeout("unix", filepath.Join(h.Root, key), 3*time.Second)
	if e != nil {
		http.Error(w, "target unavailable", 409)
		return
	}
	defer guest.Close()
	stream, b, e := http.NewResponseController(w).Hijack()
	if e != nil {
		return
	}
	defer stream.Close()
	if _, e = b.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: reef-memory\r\nConnection: Upgrade\r\n\r\n"); e != nil || b.Flush() != nil {
		return
	}
	relay(stream, b.Reader, guest)
}
func relay(stream net.Conn, reader io.Reader, local net.Conn) {
	deadline := time.Now().Add(5 * time.Minute)
	stream.SetDeadline(deadline)
	local.SetDeadline(deadline)
	done := make(chan struct{})
	go func() { io.Copy(stream, local); close(done); stream.Close() }()
	io.Copy(local, reader)
	local.Close()
	<-done
}
func (h *Host) tunnel(id, marker string) (net.Listener, string, error) {
	cfg := h.remote.TLS.Clone()
	cfg.ServerName = id
	conn, e := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", h.remote.Peers[id], cfg)
	if e != nil {
		return nil, "", e
	}
	conn.SetDeadline(time.Now().Add(6 * time.Second))
	_, e = fmt.Fprintf(conn, "POST /v1/memory/%s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: reef-memory\r\nContent-Length: 0\r\n\r\n", marker, id)
	if e != nil {
		conn.Close()
		return nil, "", e
	}
	reader := bufio.NewReader(conn)
	res, e := http.ReadResponse(reader, nil)
	if e != nil || res.StatusCode != 101 {
		conn.Close()
		return nil, "", errors.New("destination rejected memory tunnel")
	}
	path := filepath.Join(h.Root, marker)
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		conn.Close()
		return nil, "", e
	}
	l.SetDeadline(time.Now().Add(10 * time.Second))
	go func() {
		defer conn.Close()
		defer l.Close()
		c, e := l.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		relay(conn, reader, c)
	}()
	return l, path, nil
}

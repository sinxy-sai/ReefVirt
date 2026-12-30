package host

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"os"
	"time"
)

// Each configured peer gets one outbound, bounded queue. Each inbound TLS
// connection is read-only. No frame is retransmitted to another node.
type meshConfig struct {
	Name, Listen, CA, Cert, Key string
	Peers                       []string
}
type mesh struct {
	name     string
	listener net.Listener
	outputs  []chan []byte
	cancel   context.CancelFunc
}

func (b *bridge) openMesh(path string) error {
	var cfg meshConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, &cfg) != nil || !name.MatchString(cfg.Name) || cfg.Listen == "" || len(cfg.Peers) == 0 || len(cfg.Peers) > 32 {
		return errors.New("invalid mesh configuration")
	}
	ca, err := os.ReadFile(cfg.CA)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return errors.New("invalid mesh CA")
	}
	key, err := tls.LoadX509KeyPair(cfg.Cert, cfg.Key)
	if err != nil {
		return err
	}
	config := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, ClientCAs: roots, Certificates: []tls.Certificate{key}, ClientAuth: tls.RequireAndVerifyClientCert, NextProtos: []string{"reef-lan/" + cfg.Name}}
	seen := map[string]bool{}
	for _, peer := range cfg.Peers {
		host, port, err := net.SplitHostPort(peer)
		if err != nil || host == "" || port == "" || peer == cfg.Listen || seen[peer] {
			return errors.New("invalid mesh peer")
		}
		seen[peer] = true
	}
	ln, err := tls.Listen("tcp", cfg.Listen, config)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &mesh{name: cfg.Name, listener: ln, cancel: cancel}
	for _, addr := range cfg.Peers {
		queue := make(chan []byte, 64)
		m.outputs = append(m.outputs, queue)
		go publish(ctx, config, addr, queue)
	}
	b.mesh = m
	go func() {
		limit := make(chan struct{}, 64)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case limit <- struct{}{}:
				go func() {
					defer func() { <-limit }()
					defer c.Close()
					stop := context.AfterFunc(ctx, func() { c.Close() })
					defer stop()
					c.SetDeadline(time.Now().Add(5 * time.Second))
					inbound := c.(*tls.Conn)
					if inbound.HandshakeContext(ctx) != nil || inbound.ConnectionState().NegotiatedProtocol != config.NextProtos[0] {
						return
					}
					stream := framedConn{Conn: c}
					buf := make([]byte, 65536+128)
					for {
						c.SetReadDeadline(time.Now().Add(15 * time.Second))
						n, err := stream.Read(buf)
						if err != nil {
							return
						}
						if n == 1 && buf[0] == 0 {
							continue
						}
						off := 1 + int(buf[0])
						if off == 1 || off >= n {
							return
						}
						b.deliver(nil, string(buf[1:off]), buf[off:n])
					}
				}()
			default:
				c.Close()
			}
		}
	}()
	return nil
}

func publish(ctx context.Context, cfg *tls.Config, addr string, queue <-chan []byte) {
	dialer := tls.Dialer{Config: cfg, NetDialer: &net.Dialer{Timeout: 4 * time.Second}}
	for ctx.Err() == nil {
		c, err := dialer.DialContext(ctx, "tcp", addr)
		if err == nil {
			if c.(*tls.Conn).ConnectionState().NegotiatedProtocol == cfg.NextProtos[0] {
				writeFrames(ctx, c, queue)
			}
			c.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func writeFrames(ctx context.Context, c net.Conn, queue <-chan []byte) {
	stream := framedConn{Conn: c}
	heartbeat := time.NewTicker(4 * time.Second)
	defer heartbeat.Stop()
	for {
		var frame []byte
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			frame = []byte{0}
		case frame = <-queue:
		}
		c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := stream.Write(frame); err != nil {
			return
		}
	}
}
func (m *mesh) send(segment string, data []byte) {
	packet := tagged(segment, data)
	for _, queue := range m.outputs {
		select {
		case queue <- packet:
		default:
		}
	}
}
func (m *mesh) close() {
	m.cancel()
	m.listener.Close()
}

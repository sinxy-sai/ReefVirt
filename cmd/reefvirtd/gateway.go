package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// Keep descriptors, QMP connections, and the state lock with the independent
// runtime. The replaceable management listener never owns a guest.
func gateway(root string) error {
	back := filepath.Join(root, "runtime.sock")
	front := filepath.Join(root, "reef.sock")
	file, err := os.OpenFile(filepath.Join(root, ".gateway.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	probe, err := net.DialTimeout("unix", back, time.Second)
	if err != nil {
		return err
	}
	probe.Close()
	if st, e := os.Lstat(front); e == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return errors.New("occupied gateway path")
		}
		if err = os.Remove(front); err != nil {
			return err
		}
	}
	ln, err := net.Listen("unix", front)
	if err != nil {
		return err
	}
	defer ln.Close()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", back)
	}}
	defer tr.CloseIdleConnections()
	proxy := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "runtime"})
	proxy.Transport = tr
	proxy.FlushInterval = -1
	s := http.Server{Handler: proxy, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		c, end := context.WithTimeout(context.Background(), 15*time.Second)
		defer end()
		s.Shutdown(c)
		close(done)
	}()
	err = s.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	return err
}

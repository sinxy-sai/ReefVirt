package host

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

type Remote struct {
	Observers                   []string
	Listen, CA, Cert, Key, Name string
	Clients                     []string
	Peers                       map[string]string
	TLS                         *tls.Config `json:"-"`
}

func remoteConfig(file, root string) (*Remote, error) {
	b, e := os.ReadFile(file)
	if e != nil {
		return nil, e
	}
	var r Remote
	if json.Unmarshal(b, &r) != nil || !name.MatchString(r.Name) || filepath.Base(root) != r.Name || r.Listen == "" || len(r.Clients) == 0 {
		return nil, errors.New("require node name matching state directory, listen and client identities")
	}
	for id, addr := range r.Peers {
		host, port, e := net.SplitHostPort(addr)
		if !name.MatchString(id) || id == r.Name || e != nil || host == "" || port == "" || !slices.Contains(r.Clients, id) {
			return nil, errors.New("invalid peer or missing client identity")
		}
	}
	ca, e := os.ReadFile(r.CA)
	if e != nil {
		return nil, e
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid management CA")
	}
	cert, e := tls.LoadX509KeyPair(r.Cert, r.Key)
	if e != nil {
		return nil, e
	}
	r.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, RootCAs: pool, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	return &r, nil
}
func (r *Remote) listener() (net.Listener, error) {
	cfg := r.TLS.Clone()
	cfg.VerifyConnection = func(s tls.ConnectionState) error {
		if len(s.VerifiedChains) > 0 {
			for _, dns := range s.PeerCertificates[0].DNSNames {
				if slices.Contains(r.Clients, dns) {
					return nil
				}
			}
		}
		return errors.New("unregistered management client")
	}
	return tls.Listen("tcp", r.Listen, cfg)
}
func (h *Host) ServeRemote(s *http.Server) error {
	l, e := h.remote.listener()
	if e != nil {
		return e
	}
	go func() {
		if err := s.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.Close()
		}
	}()
	return nil
}

func (h *Host) heartbeat(w http.ResponseWriter, r *http.Request) {
	id := filepath.Base(h.Root)
	if h.remote != nil {
		id = h.remote.Name
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"name": id, "time": time.Now().Unix(), "version": 1})
}

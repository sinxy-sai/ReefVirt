package host

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoteIdentity(t *testing.T) {
	tmp := httptest.NewTLSServer(http.NotFoundHandler())
	defer tmp.Close()
	cert := tmp.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(tmp.Certificate())
	// The httptest identity has server-only EKU. Verify that the listener rejects it as a client.
	c := config(t)
	h := serve(t, c)
	h.remote = &Remote{Name: "test", Listen: "127.0.0.1:0", Clients: []string{"allowed"}, TLS: &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, Certificates: []tls.Certificate{cert}}}
	l, e := h.remote.listener()
	if e != nil {
		t.Fatal(e)
	}
	s := &http.Server{Handler: h.Handler()}
	go s.Serve(l)
	defer s.Close()
	client := http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}, Timeout: 2 * time.Second}
	if res, e := client.Get("https://" + l.Addr().String() + "/v1/host"); e == nil {
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		t.Fatal("anonymous client accepted")
	}
	var v struct {
		Name    string
		Version int
	}
	if json.Unmarshal([]byte(call(t, h, "GET", "heartbeat", "", 200)), &v) != nil || v.Name != "test" || v.Version != 1 {
		t.Fatal(v)
	}
	f := filepath.Join(t.TempDir(), "remote")
	os.WriteFile(f, []byte("{}"), 0600)
	if _, e := remoteConfig(f, c.Root); e == nil {
		t.Fatal("incomplete remote config")
	}
}

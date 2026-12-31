package host

import (
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEpochAndPeer(t *testing.T) {
	c := config(t)
	c.RequireEpoch = true
	h := serve(t, c)
	issue := func(n, dns string) int {
		r := httptest.NewRequest("POST", "/v1/maintenance/drain", strings.NewReader(""))
		r.Header.Set(generationHeader, n)
		if dns != "" {
			r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{}}, PeerCertificates: []*x509.Certificate{{DNSNames: []string{dns}}}}
		}
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		return w.Code
	}
	if issue("", "") != 409 || issue("10", "") != 200 {
		t.Fatal("missing epoch accepted or initial write failed")
	}
	h.Close()
	h = serve(t, c)
	h.remote = &Remote{Peers: map[string]string{"node2": "host"}, Observers: []string{"audit"}}
	if issue("9", "") != 409 || issue("11", "node2") != 403 || issue("11", "audit") != 403 || issue("10", "operator") != 200 {
		t.Fatal("unexpected role or epoch")
	}
}

package host

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTLSMesh(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// Ephemeral self-signed identity used only by the two loopback endpoints.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "reef-test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPath := write("test.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))
	keyPath := write("key.pem", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: key}))
	left, right := &bridge{}, &bridge{}
	start := func(b *bridge, file, peer string) {
		cfg := meshConfig{Name: "demo", Listen: "127.0.0.1:0", Peers: []string{peer}, CA: certPath, Cert: certPath, Key: keyPath}
		body, _ := json.Marshal(cfg)
		if err := b.openMesh(write(file, body)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(b.mesh.close)
	}
	// A unidirectional sender suffices to check forwarding and isolation.
	idle, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()
	start(right, "right.json", idle.Addr().String())
	start(left, "left.json", right.mesh.listener.Addr().String())
	p, fd, err := right.attach("tenant/lan", false)
	if err != nil {
		t.Fatal(err)
	}
	defer right.detach(p)
	c, err := net.FileConn(fd)
	fd.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	left.mesh.send("other/lan", []byte("wrong-project"))
	left.mesh.send("tenant/lan", []byte("received"))
	var buf [64]byte
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	n, err := c.Read(buf[:])
	if err != nil || string(buf[:n]) != "received" {
		t.Fatalf("receive %q: %v", buf[:n], err)
	}
}

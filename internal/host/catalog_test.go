package host

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

func TestSignedBoot(t *testing.T) {
	c := config(t)
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := x509.MarshalPKIXPublicKey(pub)
	if e != nil {
		t.Fatal(e)
	}
	c.Catalog = filepath.Join(c.Images, "pins")
	c.CatalogKey = c.Catalog + ".pub"
	save := func(name string, b []byte) {
		if e := os.WriteFile(name, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	save(c.CatalogKey, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: raw}))
	img := filepath.Join(c.Images, "pc.x86")
	initrd := filepath.Join(c.Images, "pc.initrd")
	save(img, []byte("linux"))
	save(initrd, []byte("initrd"))
	a, _ := digest(img)
	b, _ := digest(initrd)
	data, _ := json.Marshal(signedCatalog{1, map[string]string{"pc.x86": a, "pc.initrd": b}})
	save(c.Catalog, data)
	save(c.Catalog+".sig", ed25519.Sign(key, data))
	h := serve(t, c)
	if h.catalogID == "" || h.verifySource(Definition{Image: "pc.x86"}) != nil || h.verifySource(Definition{Image: "test.bin"}) == nil {
		t.Fatal("not enforcing catalog")
	}
	save(initrd, []byte("changed"))
	if h.verifySource(Definition{Image: "pc.x86"}) == nil {
		t.Fatal("changed initrd allowed")
	}
	h.Close()
	save(c.Catalog, append(data, ' '))
	if x, e := Open(c); e == nil {
		x.Close()
		t.Fatal("changed catalog accepted")
	}
}

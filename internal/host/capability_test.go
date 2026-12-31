package host

import (
	"bytes"
	"encoding/binary"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNodeLease(t *testing.T) {
	h := &Host{Config: Config{LocalDHCP: true}}
	d := Definition{Project: "p", ID: "vm", Network: "net", FixedIP: "10.2.1.3", Image: "x.raw", LAN: &lanSpec{CIDR: "10.2.1.0/24"}}
	g, e := h.guard(d)
	if e != nil {
		t.Fatal(e)
	}
	b := make([]byte, 286)
	copy(b[6:], g.mac[:])
	copy(b[70:], g.mac[:])
	b[12] = 8
	b[14] = 0x45
	b[23] = 17
	b[35] = 68
	b[37] = 67
	copy(b[42:], []byte{1, 1, 6})
	binary.BigEndian.PutUint32(b[278:], 0x63825363)
	copy(b[282:], []byte{53, 1, 1, 255})
	if reply := g.dhcp(b); len(reply) != 342 || !bytes.Equal(reply[58:62], []byte{10, 2, 1, 3}) {
		t.Fatal("DHCP")
	}
	b[6] ^= 1
	if g.dhcp(b) != nil {
		t.Fatal("wrong port")
	}
	d.FixedIP = "10.3.1.1"
	if _, e = h.guard(d); e == nil {
		t.Fatal("bad lease")
	}
}
func TestImageIntegrity(t *testing.T) {
	c := config(t)
	h := serve(t, c)
	r := httptest.NewRequest("PUT", "/v1/images/other.bin", strings.NewReader("example"))
	r.Header.Set("X-Shoal-Image-SHA256", strings.Repeat("f", 64))
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	if w.Code != 409 {
		t.Fatal(w.Code)
	}
	call(t, h, "GET", "images/other.bin", "", 404)
	if call(t, h, "GET", "images/test.bin", "", 200) != "test" {
		t.Fatal("image bytes")
	}
	if h.verifySource(Definition{Image: "test.bin", ImageDigest: "wrong"}) == nil {
		t.Fatal("digest ignored")
	}
}

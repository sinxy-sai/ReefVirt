package host

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestMemoryAuthorization(t *testing.T) {
	h := serve(t, config(t))
	h.tunnels.Store(".move-1", "node")
	call(t, h, "POST", "memory/.move-1", "", 403)
	call(t, h, "POST", "memory/.move-2", "", 403)
}
func TestRemoteMigration(t *testing.T) {
	certs := os.Getenv("REEF_TEST_TLS")
	if certs == "" {
		t.Skip("set REEF_TEST_TLS, TEST_QEMU, MINNOWVM, X86_IMAGES")
	}
	dir := t.TempDir()
	start := func(id string) (*Host, string) {
		c := config(t)
		c.Root = filepath.Join(dir, id)
		c.Memory = 512
		c.Binary = os.Getenv("MINNOWVM")
		c.QEMU = os.Getenv("TEST_QEMU")
		c.Images = os.Getenv("X86_IMAGES")
		h := serve(t, c)
		var e error
		h.remote, e = remoteConfig(filepath.Join(certs, id+".json"), c.Root)
		if e != nil {
			t.Fatal(e)
		}
		l, e := h.remote.listener()
		if e != nil {
			t.Fatal(e)
		}
		s := &http.Server{Handler: h.Handler()}
		go s.Serve(l)
		t.Cleanup(func() { s.Close() })
		return h, l.Addr().String()
	}
	a, aa := start("node1")
	b, bb := start("node2")
	a.remote.Peers["node2"] = bb
	b.remote.Peers["node1"] = aa
	call(t, a, "POST", "domains", `{"id":"pc","project":"cloud","name":"vm","network":"lan","image":"debian.x86","memoryMiB":256,"diskMiB":8}`, 201)
	call(t, a, "POST", "domains/pc/start", "", 200)
	until(t, a, "pc", "GUEST-READY")
	call(t, a, "POST", "domains/pc/console", `{"text":"echo sentinel >/tmp/persist; echo done-$((200+23))\r"}`, 200)
	until(t, a, "pc", "done-223")
	b.CPUModel = "max"
	call(t, a, "POST", "domains/pc/migrate", `{"target":"peer:node2"}`, 409)
	call(t, a, "GET", "domains/pc", "", 200)
	b.mu.Lock()
	b.CPUModel = "qemu64"
	b.mu.Unlock()
	call(t, a, "POST", "domains/pc/migrate", `{"target":"peer:node2"}`, 200)
	call(t, a, "GET", "domains/pc", "", 404)
	call(t, b, "POST", "domains/pc/console", `{"text":"cat /tmp/persist\r"}`, 200)
	until(t, b, "pc", "sentinel")
}

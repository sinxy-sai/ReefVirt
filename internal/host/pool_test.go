package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPoolIdentity(t *testing.T) {
	c := config(t)
	c.Pool = "posix"
	c.PoolID = "fleet"
	if c.checkPool() == nil {
		t.Fatal("missing marker")
	}
	path := filepath.Join(filepath.Dir(c.Root), ".reef-pool")
	os.WriteFile(path, []byte("fleet\n"), 0600)
	h := serve(t, c)
	if h.report().PoolID != "fleet" {
		t.Fatal("missing report")
	}
	os.WriteFile(path, []byte("other\n"), 0600)
	call(t, h, "GET", "host", "", 503)
	if validFS("cephfs", 0x6969) || validFS("nfs", 0xc36400) || !validFS("nfs", 0x6969) || !validFS("cephfs", 0xc36400) {
		t.Fatal("filesystem")
	}
}

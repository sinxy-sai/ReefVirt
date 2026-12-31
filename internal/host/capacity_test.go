package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSharedCapacity(t *testing.T) {
	c := config(t)
	c.PoolID = "pool"
	c.Pool = "posix"
	c.RequireCapacity = true
	parent := filepath.Dir(c.Root)
	if e := os.WriteFile(filepath.Join(parent, ".reef-pool"), []byte("pool\n"), 0600); e != nil {
		t.Fatal(e)
	}
	requireFailure := func() {
		if h, e := Open(c); e == nil {
			h.Close()
			t.Fatal("invalid capacity allowed")
		}
	}
	requireFailure()
	a := allocation{"pool", 120, 10, map[string]int64{"state": 64, "peer": 64}}
	save := func() {
		if e := writeMetadata(parent, ".reef-capacity.json", a); e != nil {
			t.Fatal(e)
		}
	}
	save()
	requireFailure()
	a.Nodes["peer"] = 32
	save()
	h := serve(t, c)
	if h.report().PoolAssigned != 96 {
		t.Fatal(h.report())
	}
	a.Nodes["peer"] = 46
	save()
	call(t, h, "GET", "host", "", 503)
}
func TestAttachmentCommit(t *testing.T) {
	c := config(t)
	h := serve(t, c)
	v := Volume{ID: "v", Name: "n", Project: "p", Disk: 2}
	if err := h.createVolume(v); err != nil {
		t.Fatal(err)
	}
	dir := h.volumePath(v.ID, "")
	next := v
	next.Attached = "vm"
	for _, tx := range []attachmentChange{{v, next}, {next, v}} {
		if err := writeMetadata(dir, "attachment.json", tx); err != nil {
			t.Fatal(err)
		}
		h.Close()
		h = serve(t, c)
		if h.unsafeVolumes || h.volumes["v"] != v {
			t.Fatal("unexpected ownership")
		}
		if _, err := os.Stat(filepath.Join(dir, "attachment.json")); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	next.ID = "other"
	if err := writeMetadata(dir, "attachment.json", attachmentChange{v, next}); err != nil {
		t.Fatal(err)
	}
	h.Close()
	h = serve(t, c)
	if !h.unsafeVolumes {
		t.Fatal("corrupt transition ignored")
	}
}

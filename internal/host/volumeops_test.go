package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTransferAndClone(t *testing.T) {
	base := t.TempDir()
	c := config(t)
	if e := os.WriteFile(filepath.Join(base, ".reef-pool"), []byte("pool\n"), 0600); e != nil {
		t.Fatal(e)
	}
	c.Pool = "posix"
	c.PoolID = "pool"
	c.Root = filepath.Join(base, "a")
	a := serve(t, c)
	c.Root = filepath.Join(base, "b")
	b := serve(t, c)
	call(t, a, "POST", "volumes", `{"id":"vol","name":"source","project":"p","diskMiB":1}`, 201)
	f, e := os.OpenFile(a.volumePath("vol", "disk.raw"), os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte("data")); e != nil {
		t.Fatal(e)
	}
	f.Close()
	call(t, a, "POST", "volumes/vol/grow", `{"diskMiB":3}`, 200)
	call(t, a, "POST", "volumes/vol/grow", `{"diskMiB":1}`, 409)
	call(t, a, "POST", "volumes/vol/snapshot", `{"id":"snap","name":"snap"}`, 200)
	call(t, a, "POST", "volumes/snap/clone", `{"id":"copy","name":"copy"}`, 200)
	if !a.volumes["snap"].ReadOnly || a.volumes["copy"].ReadOnly {
		t.Fatal("snapshot flags")
	}
	move := `{"source":"a","target":"b","project":"p","poolID":"pool"}`
	call(t, b, "POST", "volumes/vol/claim", move, 409)
	call(t, a, "POST", "volumes/vol/prepare", move, 200)
	call(t, a, "DELETE", "volumes/vol", "", 409)
	call(t, a, "POST", "volumes/vol/attach", `{"instance":"a"}`, 409)
	call(t, b, "POST", "volumes/vol/claim", move, 200)
	if strings.Contains(call(t, a, "GET", "host", "", 200), `"id":"vol"`) {
		t.Fatal("duplicate")
	}
	for _, p := range []string{a.volumePath("copy", "disk.raw"), b.volumePath("vol", "disk.raw")} {
		buf, e := os.ReadFile(p)
		if e != nil || len(buf) != 3<<20 || string(buf[:4]) != "data" {
			t.Fatal(p, e)
		}
	}
}
func TestGrowthReplay(t *testing.T) {
	c := config(t)
	a := serve(t, c)
	v := Volume{ID: "v", Project: "p", Name: "test", Disk: 1}
	if e := a.createVolume(v); e != nil {
		t.Fatal(e)
	}
	v.Disk = 3
	if e := writeMetadata(a.volumePath("v", ""), "growth.json", v); e != nil {
		t.Fatal(e)
	}
	a.Close()
	a = serve(t, c)
	if a.volumes["v"].Disk != 3 || !a.validVolume(v) {
		t.Fatal("pending resize")
	}
}

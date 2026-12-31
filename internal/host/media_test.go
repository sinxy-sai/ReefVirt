package host

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCloudDisk(t *testing.T) {
	c := config(t)
	c.QEMU = "qemu"
	c.Memory = 16384
	c.Storage = 204800
	h := serve(t, c)
	call(t, h, "PUT", "images/os.raw", "root", 201)
	s := Definition{ID: "vm", Name: "vm", Project: "p", Network: "n", Memory: 8192, CPUs: 4, Disk: 102400, Image: "os.raw"}
	d, e := h.define(s)
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(h.path(s.ID, "disk.raw"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var b [4]byte
	f.Read(b[:])
	st, _ := f.Stat()
	if string(b[:]) != "root" || st.Size() != 100<<30 || len(h.bootArgs(d, h.path(s.ID, ""))) != 0 {
		t.Fatal(st)
	}
	s.ID = "bad"
	s.Name = "bad"
	s.Image = "bad.qcow2"
	call(t, h, "PUT", "images/bad.qcow2", "broken", 201)
	if _, e = h.define(s); e == nil {
		t.Fatal("bad qcow2 accepted")
	}
}
func TestProvisionTools(t *testing.T) {
	for _, tool := range []string{"genisoimage", "qemu-img"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool)
		}
	}
	c := config(t)
	c.QEMU = "qemu"
	c.Memory = 512
	h := serve(t, c)
	src := filepath.Join(c.Images, "os.qcow2")
	if e := exec.Command("qemu-img", "create", "-f", "qcow2", src, "16M").Run(); e != nil {
		t.Fatal(e)
	}
	s := Definition{ID: "vm", Name: "vm", Project: "p", Network: "n", Memory: 256, Disk: 8, Image: "os.qcow2", Seed: &Seed{UserData: "#cloud-config"}}
	if _, e := h.define(s); e == nil {
		t.Fatal("truncated image")
	}
	s.Disk = 32
	d, e := h.define(s)
	if e != nil {
		t.Fatal(e)
	}
	data, _ := os.ReadFile(h.path("vm", "seed.iso"))
	if !bytes.Contains(data, []byte("#cloud-config")) || d.Seed != nil || strings.Contains(call(t, h, "GET", "host", "", 200), "cloud-config") {
		t.Fatal("seed handling")
	}
}

func TestGuestServices(t *testing.T) {
	c := config(t)
	h := serve(t, c)
	call(t, h, "POST", "domains", spec("a", "p", "test.bin"), 201)
	for _, op := range []string{"shutdown", "guest-ping", "guest-exec", "display"} {
		call(t, h, "POST", "domains/a/"+op, "", 409)
	}
}

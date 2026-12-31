package host

import (
	"os"
	"strings"
	"testing"
)

func TestQuarantine(t *testing.T) {
	c := config(t)
	h := serve(t, c)
	for _, id := range []string{"good", "broken"} {
		call(t, h, "POST", "domains", spec(id, "lab", "test.bin"), 201)
	}
	h.Close()
	if e := os.WriteFile(h.path("broken", "domain.json"), []byte("{"), 0600); e != nil {
		t.Fatal(e)
	}
	h = serve(t, c)
	call(t, h, "GET", "domains/good", "", 200)
	if !strings.Contains(call(t, h, "GET", "host", "", 200), "domain/broken") {
		t.Fatal("no fault")
	}
	call(t, h, "POST", "domains", spec("broken", "lab", "test.bin"), 409)
	call(t, h, "POST", "domains", spec("extra", "lab", "test.bin"), 409)
}
func TestProcessTime(t *testing.T) {
	if cpuTime("9 (a b)c) S 1 2 3 4 5 6 7 8 9 10 70 32 4 5", 100) != 1020000000 || cpuTime("", 100) != 0 {
		t.Fatal("aggregate CPU parsing")
	}
}
func TestPrivateBoot(t *testing.T) {
	c := config(t)
	c.QEMU = "qemu"
	h := serve(t, c)
	for _, img := range []string{"removed.raw", "old.qcow2"} {
		if h.bootMedia(Definition{Image: img}, c.Root) != nil {
			t.Fatal(img)
		}
	}
	d := Definition{Image: "setup.iso"}
	if h.bootMedia(d, c.Root) == nil {
		t.Fatal("missing installer")
	}
	if e := os.WriteFile(c.Root+"/ejected", nil, 0600); e != nil {
		t.Fatal(e)
	}
	if h.bootMedia(d, c.Root) != nil {
		t.Fatal("ejected installer required")
	}
}
func TestCancellationOrder(t *testing.T) {
	c := config(t)
	h := serve(t, c)
	call(t, h, "POST", "domains", spec("vm-present", "p", "test.bin"), 201)
	call(t, h, "POST", "reservations/vm-present/cancel", "", 409)
	for range 2 {
		call(t, h, "POST", "reservations/vm-absent/cancel", "", 200)
	}
	h.Close()
	h = serve(t, c)
	call(t, h, "POST", "domains", spec("vm-absent", "p", "test.bin"), 409)
}
func TestMaintenance(t *testing.T) {
	c := config(t)
	h := serve(t, c)
	call(t, h, "POST", "maintenance/drain", "", 200)
	h.Close()
	h = serve(t, c)
	call(t, h, "POST", "domains", spec("x", "p", "test.bin"), 409)
	if !h.maintenance {
		t.Fatal("reboot lost drain")
	}
	call(t, h, "POST", "maintenance/activate", "", 200)
	call(t, h, "POST", "domains", spec("x", "p", "test.bin"), 201)
}

package host

import (
	"encoding/binary"
	"net/netip"
	"slices"
	"testing"
)

func TestLANPolicy(t *testing.T) {
	h := &Host{filters: map[string]networkPolicy{"p/lan": {Rules: []filterRule{{"out", "tcp", netip.MustParsePrefix("10.0.2.0/24"), 443}}}}}
	d := Definition{ID: "id", Project: "p", Network: "lan", Image: "os.raw", FixedIP: "10.0.1.2"}
	g, e := h.guard(d)
	if e != nil {
		t.Fatal(e)
	}
	b := make([]byte, 54)
	copy(b[6:], g.mac[:])
	b[12] = 8
	b[14] = 0x45
	b[17] = 40
	b[23] = 6
	copy(b[26:], []byte{10, 0, 1, 2, 10, 0, 2, 5})
	binary.BigEndian.PutUint16(b[36:], 443)
	if !g.allow(b, true) || g.allow(b, false) {
		t.Fatal("direction")
	}
	for _, i := range []int{6, 12, 14, 20, 26, 30, 36} {
		b[i] ^= 1
		if g.allow(b, true) {
			t.Fatal("filter", i)
		}
		b[i] ^= 1
	}
	for n := 0; n < len(b); n++ {
		if g.allow(b[:n], true) {
			t.Fatal("short frame")
		}
	}
	g.policy.BytesPerSecond = 60
	if !g.allow(b, true) || g.allow(b, true) {
		t.Fatal("rate limit")
	}
	h.Binary = "/opt/minnow"
	h.QEMU = "/usr/bin/qemu"
	h.CgroupRoot = "/sys/fs/cgroup/test"
	a, e := h.jailArgs(&domain{View: View{Definition: d}}, "/srv/p/id", nil)
	if e != nil || !slices.Contains(a, "--sandbox") || !slices.Contains(a, "--unshare-all") || slices.Contains(a, "/srv/p") || !slices.Contains(a, "/srv/p/id/disk.raw") {
		t.Fatal(e, a)
	}
}

func TestMigrationIsolation(t *testing.T) {
	h := Host{}
	d := Definition{Project: "p", Network: "private"}
	public := h.isolation(d)
	h.filters = map[string]networkPolicy{"p/private": {BytesPerSecond: 64}}
	a := h.isolation(d)
	if a == public {
		t.Fatal("unprotected peer")
	}
	h.filters["p/other"] = networkPolicy{BytesPerSecond: 1}
	if h.isolation(d) != a {
		t.Fatal("unrelated projects affect compatibility")
	}
	h.filters["p/private"] = networkPolicy{BytesPerSecond: 128}
	if h.isolation(d) == a {
		t.Fatal("changed rate limit")
	}
	h.filters["p/private"] = networkPolicy{BytesPerSecond: 64}
	h.CgroupRoot = "/sys/fs/cgroup/reef"
	if h.isolation(d) == a {
		t.Fatal("resource limits omitted")
	}
	if !slices.Contains(isolationBase(), "--clearenv") {
		t.Fatal("environment leaked")
	}
	h.Jail = true
	if h.provisionTool(d, "./staging", "", "genisoimage") == nil {
		t.Fatal("relative staging path")
	}
}

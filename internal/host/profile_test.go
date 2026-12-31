package host

import (
	"slices"
	"testing"
	"time"
)

func TestProfile(t *testing.T) {
	c := config(t)
	c.Nodes = 2
	c.IOPS = 100
	c.CPUModel = "Haswell-v4"
	c.Machine = "pc-i440fx-10.0"
	c.MigrationTimeout = 2 * time.Minute
	if err := c.profileDefaults(); err != nil {
		t.Fatal(err)
	}
	h := Host{Config: c}
	d := &domain{View: View{Definition: Definition{CPUs: 2, Memory: 256, Image: "vm.x86"}}}
	a, e := h.hardwareArgs(d)
	if e != nil || !slices.Contains(a, "--numa-nodes") || !slices.Contains(a, c.Machine) || !slices.Contains(a, "100") {
		t.Fatal(a, e)
	}
	d.CPUs = 1
	if _, e = h.hardwareArgs(d); e == nil {
		t.Fatal("unequal NUMA")
	}
	c.MigrationTimeout = 8 * time.Minute
	if c.profileDefaults() == nil {
		t.Fatal("exceeds tunnel deadline")
	}
}

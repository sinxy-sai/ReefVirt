package host

import (
	"os/exec"
	"syscall"
	"testing"
)

func TestResourceLimits(t *testing.T) {
	m := limits(Definition{CPUs: 4, Memory: 1024})
	if m["cpu.max"] != "400000 100000" || m["memory.max"] != "1342177280" || m["pids.max"] != "80" {
		t.Fatal(m)
	}
	c := config(t)
	c.PrivateNS = true
	c.CgroupRoot = t.TempDir()
	if h, e := Open(c); e == nil {
		h.Close()
		t.Fatal("invalid delegation")
	}
	h := &Host{Config: c}
	cmd := exec.Command("true")
	_, e := h.confinedStart(cmd, &domain{})
	if e == nil || cmd.Process != nil || cmd.SysProcAttr.Cloneflags&syscall.CLONE_NEWPID == 0 {
		t.Fatal("isolation not enforced")
	}
}

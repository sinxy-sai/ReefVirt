package host

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func limits(d Definition) map[string]string {
	return map[string]string{
		"memory.max":      fmt.Sprint(int64(d.Memory+256) << 20),
		"memory.swap.max": "0",
		"cpu.max":         fmt.Sprintf("%d 100000", max(1, d.CPUs)*100000),
		"pids.max":        fmt.Sprint(64 + max(1, d.CPUs)*4),
	}
}
func checkDelegation(path string) error {
	if path == "" {
		return nil
	}
	var fs syscall.Statfs_t
	if !filepath.IsAbs(path) || syscall.Statfs(path, &fs) != nil || fs.Type != 0x63677270 {
		return errors.New("require absolute delegated cgroup v2 directory")
	}
	return nil
}

// Clone into the cgroup before the guest can run. No post-exec PID race or
// silent fallback to the unconfined parent when delegation is missing.
func (h *Host) confinedStart(cmd *exec.Cmd, d *domain) (func(), error) {
	attr := &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.SysProcAttr = attr
	cleanup := func() {}
	if h.PrivateNS {
		attr.Cloneflags = syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID
	}
	if h.CgroupRoot != "" {
		if e := checkDelegation(h.CgroupRoot); e != nil {
			return cleanup, e
		}
		dir, e := os.MkdirTemp(h.CgroupRoot, "reef-"+d.ID+"-")
		if e != nil {
			return cleanup, e
		}
		cleanup = func() { os.Remove(dir) }
		for k, v := range limits(d.Definition) {
			f, e := os.OpenFile(filepath.Join(dir, k), os.O_WRONLY, 0)
			if e != nil {
				return cleanup, e
			}
			_, e = f.WriteString(v)
			f.Close()
			if e != nil {
				return cleanup, e
			}
		}
		fd, e := os.Open(dir)
		if e != nil {
			return cleanup, e
		}
		defer fd.Close()
		attr.UseCgroupFD = true
		attr.CgroupFD = int(fd.Fd())
	}
	return cleanup, cmd.Start()
}

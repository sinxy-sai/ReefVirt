package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Use kernel-mounted filesystems. Require a pre-provisioned pool identity so
// loss of a mount never creates a fresh local state directory by accident.
func (c Config) checkPool() error {
	if c.Pool == "" || c.Pool == "local" {
		if c.PoolID != "" {
			return errors.New("unexpected shared pool id")
		}
		return nil
	}
	if !name.MatchString(c.PoolID) || !filepath.IsAbs(c.Root) {
		return errors.New("expected shared pool ID and absolute root")
	}
	root := filepath.Dir(c.Root)
	var fs syscall.Statfs_t
	if err := syscall.Statfs(root, &fs); err != nil {
		return err
	}
	if !validFS(c.Pool, int64(fs.Type)) {
		return fmt.Errorf("expected mounted %s pool", c.Pool)
	}
	data, err := os.ReadFile(filepath.Join(root, ".reef-pool"))
	if err != nil || string(data) != c.PoolID+"\n" {
		return errors.New("pool identity mismatch")
	}
	return c.guardAllocations()
}
func validFS(driver string, magic int64) bool {
	switch driver {
	case "nfs":
		return magic == 0x6969
	case "cephfs":
		return magic == 0xc36400
	case "posix":
		return true
	}
	return false
}
func (h *Host) diskBudget() int {
	if h.PoolID == "" {
		return h.Storage
	}
	var info syscall.Statfs_t
	if syscall.Statfs(h.Root, &info) != nil {
		return 0
	}
	free := int(info.Bavail * uint64(info.Bsize) >> 20)
	return min(h.Storage, h.usage().UsedDisk+max(0, free-int(h.allocation.Reserve)))
}

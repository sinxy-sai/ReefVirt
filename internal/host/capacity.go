package host

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Fixed partitions make concurrent admissions independent across nodes.
// Missing or changed manifests after startup require a coordinated restart.
type allocation struct {
	Pool    string           `json:"pool"`
	Limit   int64            `json:"limitMiB"`
	Reserve int64            `json:"reserveMiB"`
	Nodes   map[string]int64 `json:"nodes"`
}

func (c Config) capacity() (allocation, [32]byte, error) {
	var a allocation
	var empty [32]byte
	if c.PoolID == "" {
		return a, empty, nil
	}
	dir := filepath.Dir(c.Root)
	data, e := os.ReadFile(filepath.Join(dir, ".reef-capacity.json"))
	if os.IsNotExist(e) && !c.RequireCapacity {
		return a, empty, nil
	}
	if e != nil {
		return a, empty, e
	}
	var fs syscall.Statfs_t
	if e = syscall.Statfs(dir, &fs); e != nil {
		return a, empty, e
	}
	total := int64(fs.Blocks * uint64(fs.Bsize) >> 20)
	if json.Unmarshal(data, &a) != nil || a.Pool != c.PoolID || a.Limit <= 0 || a.Limit > total || a.Reserve < 0 || a.Reserve >= a.Limit || a.Nodes[filepath.Base(c.Root)] < int64(c.Storage) {
		return a, empty, errors.New("invalid pool capacity or unassigned node")
	}
	left := a.Limit - a.Reserve
	for node, mib := range a.Nodes {
		if !name.MatchString(node) || mib <= 0 || mib > left {
			return a, empty, errors.New("invalid or overcommitted pool allocation")
		}
		left -= mib
	}
	return a, sha256.Sum256(data), nil
}
func (c Config) guardAllocations() error {
	_, fingerprint, e := c.capacity()
	if e != nil {
		return e
	}
	if fingerprint != c.capacityHash {
		return errors.New("pool capacity changed, reload nodes together")
	}
	return nil
}

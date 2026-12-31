package host

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

type params = map[string]any

func (h *Host) disks(id string) []string {
	var ids []string
	for _, v := range h.volumes {
		if v.Attached == id {
			ids = append(ids, v.ID)
		}
	}
	sort.Strings(ids)
	return ids
}
func (m *monitor) openBlock(node, path string) error {
	return m.run("blockdev-add", params{"driver": "raw", "node-name": node, "file": params{"driver": "file", "filename": path}}, nil)
}
func (h *Host) changeDisk(m *monitor, id string, attach bool) error {
	sum := sha256.Sum256([]byte(id))
	node := fmt.Sprintf("reef%x", sum[:8])
	device := "dev-" + node
	del := func() error { return m.run("blockdev-del", params{"node-name": node}, nil) }
	if attach {
		if err := m.openBlock(node, h.volumePath(id, "disk.raw")); err != nil {
			return err
		}
		if err := m.run("device_add", params{"driver": "virtio-blk-pci", "drive": node, "id": device, "serial": node}, nil); err != nil {
			del()
			return err
		}
		return nil
	}
	if e := m.run("device_del", params{"id": device}, nil); e != nil {
		return e
	}
	// DEVICE_DELETED is asynchronous. The node cannot close until the guest releases it.
	for i := 0; i < 60; i++ {
		if del() == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("guest unplug not confirmed; keep volume reserved until stopped")
}
func (h *Host) mountDisks(m *monitor, id string) error {
	for _, v := range h.disks(id) {
		if !h.validVolume(h.volumes[v]) {
			return errors.New("bad data disk")
		}
		if err := h.changeDisk(m, v, true); err != nil {
			return err
		}
	}
	return nil
}

// Export a point-in-time, crash-consistent copy of the system disk. The guest
// continues running; publish only after the QMP job has concluded successfully.
func (h *Host) onlineCopy(d *domain, export bool) error {
	if h.Jail {
		return errors.New("use cold backup in jail mode")
	}
	if d.proc == nil || d.proc.qmp == nil || d.State != "running" {
		return errors.New("require running x86")
	}
	dst := h.path(d.ID, "checkpoint.raw")
	if export {
		if !filepath.IsAbs(h.BackupDir) {
			return errors.New("configure a private backup directory")
		}
		dst = filepath.Join(h.BackupDir, fmt.Sprintf("%s-%d.raw", d.ID, time.Now().UnixNano()))
	} else if h.usage().UsedDisk+d.Disk > h.diskBudget() {
		return errors.New("insufficient temporary capacity")
	}
	m := d.proc.qmp
	var drives []struct {
		Inserted struct {
			Node string `json:"node-name"`
			File string
		}
	}
	if e := m.run("query-block", nil, &drives); e != nil {
		return e
	}
	source := ""
	for _, drive := range drives {
		if filepath.Base(drive.Inserted.File) == "disk.raw" && (drive.Inserted.File == h.path(d.ID, "disk.raw") || drive.Inserted.File == "/proc/self/cwd/disk.raw") {
			source = drive.Inserted.Node
			break
		}
	}
	if source == "" {
		return errors.New("system disk not found")
	}
	f, e := os.CreateTemp(filepath.Dir(dst), ".backup-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = f.Truncate(int64(d.Disk) << 20)
	f.Close()
	if e != nil {
		return e
	}
	const target = "reefbackup"
	if e = m.openBlock(target, f.Name()); e != nil {
		return e
	}
	defer m.run("blockdev-del", params{"node-name": target}, nil)
	const job = "reefcopy"
	if e = m.run("blockdev-backup", params{"device": source, "target": target, "job-id": job, "sync": "full", "auto-dismiss": false}, nil); e != nil {
		return e
	}
	defer m.run("job-dismiss", params{"id": job}, nil)
	end := time.Now().Add(10 * time.Minute)
	for time.Now().Before(end) {
		var jobs []struct{ ID, Status, Error string }
		if e = m.run("query-jobs", nil, &jobs); e != nil {
			return e
		}
		for _, j := range jobs {
			if j.ID == job && j.Status == "concluded" {
				if j.Error != "" {
					return errors.New(j.Error)
				}
				if e = os.Rename(f.Name(), dst); e != nil {
					return e
				}
				if !export {
					d.Snapshot = true
				}
				return nil
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
	m.run("job-cancel", params{"id": job}, nil)
	return errors.New("backup timed out")
}

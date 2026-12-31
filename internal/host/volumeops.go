package host

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type volumeOp struct {
	ID, Name, Source, Target, Project, PoolID string
	Disk                                      int `json:"diskMiB"`
}

func (h *Host) trackMoves() {
	for id, v := range h.volumes {
		if v.Target != "" {
			if _, e := os.Lstat(h.volumePath(id, "")); os.IsNotExist(e) {
				delete(h.volumes, id)
			}
		}
	}
}
func volumeLock(dir string) (*os.File, error) {
	f, e := os.Open(filepath.Join(dir, "disk.raw"))
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func (h *Host) finishVolume(v Volume) error {
	v.Target = ""
	if e := writeMetadata(h.volumePath(v.ID, ""), "volume.json", v); e != nil {
		return e
	}
	h.volumes[v.ID] = v
	return nil
}
func (h *Host) claim(id string, req volumeOp) (Volume, error) {
	var v Volume
	bad := errors.New("incompatible or unprepared volume")
	here := filepath.Base(h.Root)
	if !name.MatchString(id) || !name.MatchString(req.Source) || req.Source == here || h.PoolID == "" || req.PoolID != h.PoolID || h.maintenance || len(h.faults) != 0 {
		return v, bad
	}
	src := filepath.Join(filepath.Dir(h.Root), req.Source, ".volumes", id)
	dst := h.volumePath(id, "")
	lock, e := volumeLock(src)
	if e != nil {
		return v, e
	}
	defer lock.Close()
	b, e := os.ReadFile(filepath.Join(src, "volume.json"))
	if e != nil || json.Unmarshal(b, &v) != nil || !v.valid() || v.ID != id || v.Attached != "" || v.Target != here || req.Project != v.Project || h.usage().UsedDisk+v.Disk > h.Storage {
		return v, bad
	}
	if st, e := lock.Stat(); e != nil || !st.Mode().IsRegular() || st.Size() != int64(v.Disk)<<20 {
		return v, bad
	}
	for _, x := range h.volumes {
		if x.ID == id || x.Project == v.Project && strings.EqualFold(x.Name, v.Name) {
			return v, bad
		}
	}
	if _, e := os.Lstat(dst); !os.IsNotExist(e) {
		return v, bad
	}
	if e = os.Rename(src, dst); e != nil {
		return v, e
	}
	h.volumes[id] = v
	if e = h.finishVolume(v); e != nil {
		return v, errors.New("volume moved, finalize on destination")
	}
	return h.volumes[id], nil
}
func (h *Host) modifyVolume(v Volume, op string, q volumeOp) (Volume, error) {
	bad := errors.New("check volume state, pool, size and capacity")
	if v.Attached != "" || !h.validVolume(v) || len(h.faults) > 0 {
		return v, bad
	}
	dir := h.volumePath(v.ID, "")
	lock, e := volumeLock(dir)
	if e != nil {
		return v, e
	}
	defer lock.Close()
	if op == "cancel-move" {
		if v.Target == "" {
			return v, bad
		}
		e := h.finishVolume(v)
		return h.volumes[v.ID], e
	}
	if op == "prepare" {
		if h.PoolID == "" || h.PoolID != q.PoolID || !name.MatchString(q.Target) || q.Target == filepath.Base(h.Root) || v.Target != "" && v.Target != q.Target {
			return v, bad
		}
		v.Target = q.Target
		if e = writeMetadata(dir, "volume.json", v); e != nil {
			return v, e
		}
		h.volumes[v.ID] = v
		return v, nil
	}
	if v.Target != "" {
		return v, bad
	}
	switch op {
	case "clone", "snapshot":
		dst := Volume{ID: q.ID, Name: q.Name, Project: v.Project, Disk: v.Disk, ReadOnly: op == "snapshot"}
		if q.Disk != 0 {
			dst.Disk = q.Disk
		}
		if dst.Disk < v.Disk {
			return v, bad
		}
		return dst, h.createVolume(dst, lock)
	case "grow":
		if v.ReadOnly || q.Disk <= v.Disk || q.Disk > 2097152 || h.usage().UsedDisk+q.Disk-v.Disk > h.diskBudget() {
			return v, bad
		}
		old := v.Disk
		v.Disk = q.Disk
		if e = writeMetadata(dir, "growth.json", v); e != nil {
			return v, e
		}
		if e = h.finishGrowth(v, old); e != nil {
			h.quarantine("growth", v.ID)
			h.unsafeVolumes = true
			return v, e
		}
		h.volumes[v.ID] = v
		return v, nil
	}
	return v, bad
}
func (h *Host) finishGrowth(v Volume, old int) error {
	dir := h.volumePath(v.ID, "")
	f, e := os.OpenFile(filepath.Join(dir, "disk.raw"), os.O_WRONLY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() != int64(old)<<20 && st.Size() != int64(v.Disk)<<20 {
		return errors.New("unexpected volume size")
	}
	if e = f.Truncate(int64(v.Disk) << 20); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = writeMetadata(dir, "volume.json", v); e != nil {
		return e
	}
	return os.Remove(filepath.Join(dir, "growth.json"))
}
func (h *Host) replayGrowth(v *Volume) bool {
	b, e := os.ReadFile(h.volumePath(v.ID, "growth.json"))
	if os.IsNotExist(e) {
		return true
	}
	var next Volume
	if e != nil || json.Unmarshal(b, &next) != nil || !next.valid() || next.Disk < v.Disk || v.Attached != "" || v.ReadOnly || v.Target != "" {
		return false
	}
	old := v.Disk
	v.Disk = next.Disk
	return *v == next && h.finishGrowth(*v, old) == nil
}

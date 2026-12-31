package host

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type Volume struct {
	Target   string `json:"movingTo,omitempty"`
	ReadOnly bool   `json:"snapshot,omitempty"`
	ID       string `json:"id"`
	Project  string `json:"project"`
	Name     string `json:"name"`
	Disk     int    `json:"diskMiB"`
	Attached string `json:"attachedTo,omitempty"`
}

func (h *Host) volumePath(id, file string) string { return filepath.Join(h.Root, ".volumes", id, file) }
func (h *Host) attached(id string) string {
	for _, v := range h.volumes {
		if v.Attached == id {
			return v.ID
		}
	}
	return ""
}
func (h *Host) hasSlot(d *domain) bool {
	return h.attached(d.ID) == "" || d.x86() && len(h.disks(d.ID)) < 8
}
func (v Volume) valid() bool {
	return name.MatchString(v.ID) && name.MatchString(v.Project) && name.MatchString(v.Name) && v.Disk >= 1 && v.Disk <= 2097152
}
func (h *Host) validVolume(v Volume) bool {
	st, err := os.Lstat(h.volumePath(v.ID, "disk.raw"))
	return err == nil && st.Mode().IsRegular() && st.Size() == int64(v.Disk)<<20
}
func (h *Host) loadVolumes() error {
	h.volumes = make(map[string]Volume)
	dir := h.volumePath("", "")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || !name.MatchString(e.Name()) {
			continue
		}
		var v Volume
		data, err := os.ReadFile(h.volumePath(e.Name(), "volume.json"))
		if err != nil || json.Unmarshal(data, &v) != nil || !v.valid() || v.ID != e.Name() || !h.replayGrowth(&v) || !h.validVolume(v) {
			h.quarantine("volume", e.Name())
			h.unsafeVolumes = true
			continue
		}
		if v.Attached != "" {
			d := h.machines[v.Attached]
			if d == nil || d.Project != v.Project || !h.hasSlot(d) {
				h.quarantine("attachment", v.ID)
				if d != nil {
					h.unsafeVolumes = true
				}
				continue
			}
		}
		h.volumes[v.ID] = v
	}
	return nil
}
func writeMetadata(dir, file string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".meta-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, file))
}
func (h *Host) createVolume(v Volume, source ...io.Reader) error {
	if h.maintenance || len(h.faults) > 0 {
		return errors.New("repair quarantined resources first")
	}
	if !v.valid() || v.Attached != "" || h.usage().UsedDisk+v.Disk > h.diskBudget() {
		return errors.New("invalid volume or insufficient space")
	}
	for _, other := range h.volumes {
		if v.ID == other.ID || v.Project == other.Project && strings.EqualFold(v.Name, other.Name) {
			return errors.New("volume already exists")
		}
	}
	dir, err := os.MkdirTemp(h.volumePath("", ""), ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	disk, err := os.OpenFile(filepath.Join(dir, "disk.raw"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if len(source) > 0 {
		if _, err = io.Copy(disk, source[0]); err != nil {
			disk.Close()
			return err
		}
	}
	err = disk.Truncate(int64(v.Disk) << 20)
	if err == nil {
		err = disk.Sync()
	}
	disk.Close()
	if err != nil {
		return err
	}
	if err = writeMetadata(dir, "volume.json", v); err != nil {
		return err
	}
	if err = os.Rename(dir, h.volumePath(v.ID, "")); err != nil {
		return err
	}
	h.volumes[v.ID] = v
	return nil
}
func (h *Host) volumeRoute(r *http.Request, b []byte) (any, int, error) {
	if h.unsafeVolumes {
		return nil, 409, errors.New("repair volume metadata first")
	}
	id := r.PathValue("id")
	if id == "" {
		var v Volume
		if json.Unmarshal(b, &v) != nil || v.Target != "" || v.ReadOnly {
			return nil, 400, errors.New("invalid volume")
		}
		if err := h.createVolume(v); err != nil {
			return nil, 409, err
		}
		return v, 201, nil
	}
	action := r.PathValue("action")
	var q volumeOp
	if action == "claim" {
		if json.Unmarshal(b, &q) != nil {
			return nil, 400, errors.New("invalid transfer")
		}
		v, e := h.claim(id, q)
		if e != nil {
			return nil, 409, e
		}
		return v, 200, nil
	}
	v, ok := h.volumes[id]
	if !ok {
		return nil, 404, errors.New("unknown volume")
	}
	switch action {
	case "clone", "snapshot", "grow", "prepare", "cancel-move":
		if json.Unmarshal(b, &q) != nil {
			return nil, 400, errors.New("invalid volume operation")
		}
		result, e := h.modifyVolume(v, action, q)
		if e != nil {
			return nil, 409, e
		}
		return result, 200, nil
	}
	if v.Target != "" {
		return nil, 409, errors.New("volume transferring")
	}
	if r.Method == "DELETE" {
		if v.Attached != "" {
			return nil, 409, errors.New("volume in use")
		}
		dst := h.volumePath(".removing-"+id, "")
		if err := os.Rename(h.volumePath(id, ""), dst); err != nil {
			return nil, 409, err
		}
		delete(h.volumes, id)
		if err := os.RemoveAll(dst); err != nil {
			return nil, 500, err
		}
		return struct{}{}, 200, nil
	}
	var req struct{ Instance string }
	if json.Unmarshal(b, &req) != nil {
		return nil, 400, errors.New("expected instance")
	}
	d := h.machines[req.Instance]
	op := r.PathValue("action")
	hot := strings.HasPrefix(op, "hot-")
	if d == nil || d.Project != v.Project || hot && (d.State != "running" || d.proc == nil || d.proc.qmp == nil) || !hot && d.proc != nil {
		return nil, 409, errors.New("require a stopped domain in the same project")
	}
	switch strings.TrimPrefix(op, "hot-") {
	case "attach":
		if v.ReadOnly || v.Attached != "" || !h.hasSlot(d) || !h.validVolume(v) {
			return nil, 409, errors.New("volume or device unavailable")
		}
		v.Attached = d.ID
	case "detach":
		if v.Attached != d.ID {
			return nil, 409, errors.New("attachment mismatch")
		}
		v.Attached = ""
	default:
		return nil, 400, errors.New("invalid volume action")
	}
	if h.Jail && hot {
		return nil, 409, errors.New("jail requires cold volume attachment")
	}
	if hot {
		if e := h.changeDisk(d.proc.qmp, id, v.Attached != ""); e != nil {
			return nil, 409, e
		}
	}
	if err := writeMetadata(h.volumePath(id, ""), "volume.json", v); err != nil {
		if hot && v.Attached != "" {
			if e := h.changeDisk(d.proc.qmp, id, false); e != nil {
				h.stop(d)
			}
		}
		return nil, 500, err
	}
	h.volumes[id] = v
	return v, 200, nil
}

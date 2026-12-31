package host

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type attachmentChange struct{ Before, After Volume }

// Once runtime ownership is reacquired no old guest can be resumed.
// The atomic volume.json rename is the commit point for the next boot.
func (h *Host) reconcileDisk(v Volume) bool {
	path := h.volumePath(v.ID, "attachment.json")
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return true
	}
	var tx attachmentChange
	if e != nil || json.Unmarshal(b, &tx) != nil || v != tx.Before && v != tx.After {
		return false
	}
	other := tx.After
	other.Attached = tx.Before.Attached
	if other != tx.Before || (tx.Before.Attached == "") == (tx.After.Attached == "") {
		return false
	}
	return os.Remove(path) == nil
}
func (h *Host) changeAttachment(d *domain, v Volume) error {
	dir := h.volumePath(v.ID, "")
	tx := attachmentChange{h.volumes[v.ID], v}
	if e := writeMetadata(dir, "attachment.json", tx); e != nil {
		return e
	}
	// A timeout can leave QEMU using the disk. Block further volume writes
	// until a cold restart reconciles the commit, never hand it to another VM.
	fail := func(e error) error {
		h.unsafeVolumes = true
		h.quarantine("attachment", v.ID)
		return e
	}
	if e := h.changeDisk(d.proc.qmp, v.ID, v.Attached != ""); e != nil {
		return fail(e)
	}
	if e := writeMetadata(dir, "volume.json", v); e != nil {
		return fail(e)
	}
	h.volumes[v.ID] = v
	if e := os.Remove(filepath.Join(dir, "attachment.json")); e != nil {
		return fail(e)
	}
	return nil
}

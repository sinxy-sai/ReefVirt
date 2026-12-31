package host

import (
	"errors"
	"os"
	"path/filepath"
)

func (h *Host) kvm() bool {
	if h.QEMU == "" || h.Accel == "tcg" {
		return false
	}
	f, e := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if e != nil {
		return false
	}
	f.Close()
	return true
}
func (h *Host) verifySource(d Definition) error {
	if h.trusted != nil {
		return h.verifyCatalog(d)
	}
	if d.ImageDigest == "" {
		return nil
	}
	sum, e := digest(filepath.Join(h.Images, d.Image))
	if e != nil || sum != d.ImageDigest {
		return errors.New("template SHA-256 mismatch")
	}
	return nil
}

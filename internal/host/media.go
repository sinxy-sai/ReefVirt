package host

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"

	"path/filepath"
	"strings"
)

func (d Definition) media() bool {
	switch filepath.Ext(d.Image) {
	case ".raw", ".qcow2", ".iso":
		return true
	}
	return false
}

// Reject linked or external data before invoking qemu-img on a trusted template.
func standalone(path string, limit int64) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	var buf [104]byte
	if _, e = io.ReadFull(f, buf[:]); e != nil {
		return e
	}
	b := binary.BigEndian
	v := b.Uint32(buf[4:])
	if string(buf[:4]) != "QFI\xfb" || (v != 2 && v != 3) || b.Uint64(buf[8:]) != 0 || b.Uint32(buf[16:]) != 0 || b.Uint64(buf[24:]) > uint64(limit) || v == 3 && b.Uint64(buf[72:])&4 != 0 {
		return errors.New("require standalone QCOW2 within disk capacity")
	}
	return nil
}
func (h *Host) provision(dir string, s Definition) error {
	target := filepath.Join(dir, "disk.raw")
	src := filepath.Join(h.Images, s.Image)
	n := int64(s.Disk) << 20
	if strings.HasSuffix(s.Image, ".qcow2") {
		if err := standalone(src, n); err != nil {
			return err
		}
		if err := h.provisionTool(s, dir, src, "qemu-img", "convert", "-f", "qcow2", "-O", "raw", src, target); err != nil {
			return errors.New("qemu-img conversion failed")
		}
	}
	disk, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer disk.Close()
	if strings.HasSuffix(s.Image, ".raw") {
		in, e := os.Open(src)
		if e != nil {
			return e
		}
		defer in.Close()
		st, e := in.Stat()
		if e != nil || st.Size() > n {
			return errors.New("system disk too small")
		}
		if _, e = io.Copy(disk, in); e != nil {
			return e
		}
	}
	if err = disk.Truncate(n); err != nil {
		return err
	}
	if err = disk.Sync(); err != nil {
		return err
	}
	if s.UEFI {
		if h.Firmware == "" || h.Vars == "" {
			return errors.New("UEFI not configured")
		}
		b, e := os.ReadFile(h.Vars)
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(dir, "vars.fd"), b, 0600); e != nil {
			return e
		}
	}
	if s.Seed != nil {
		return h.makeSeed(dir, s)
	}
	return nil
}

type Seed struct {
	SSHKey   string `json:"sshKey,omitempty"`
	UserData string `json:"userData,omitempty"`
	Network  string `json:"networkConfig,omitempty"`
}

func (h *Host) makeSeed(dir string, s Definition) error {
	tmp, err := os.MkdirTemp(dir, ".seed-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	meta := map[string]any{"instance-id": s.ID, "local-hostname": s.Name}
	if s.Seed.SSHKey != "" {
		meta["public-keys"] = []string{s.Seed.SSHKey}
	}
	b, _ := json.Marshal(meta)
	files := map[string]string{"meta-data": string(b), "user-data": s.Seed.UserData}
	if s.Seed.Network != "" {
		files["network-config"] = s.Seed.Network
	}
	for k, v := range files {
		if e := os.WriteFile(filepath.Join(tmp, k), []byte(v), 0600); e != nil {
			return e
		}
	}
	return h.provisionTool(s, dir, "", "genisoimage", "-quiet", "-output", filepath.Join(dir, "seed.iso"), "-volid", "cidata", "-joliet", "-rock", tmp)
}

func (h *Host) bootArgs(d *domain, dir string) []string {
	return h.bootArgsAt(d, dir, dir)
}
func (h *Host) bootArgsAt(d *domain, dir, mediaDir string) []string {
	var a []string
	if !d.media() {
		a = append(a, "--kernel", filepath.Join(h.Images, d.Image))
		if d.x86() {
			a = append(a, "--initrd", filepath.Join(h.Images, d.initrd()))
		}
	} else if strings.HasSuffix(d.Image, ".iso") {
		if _, e := os.Stat(filepath.Join(dir, "ejected")); os.IsNotExist(e) {
			a = append(a, "--iso", filepath.Join(h.Images, d.Image))
		}
	}
	if d.UEFI {
		a = append(a, "--uefi", h.Firmware, "--uefi-vars", filepath.Join(mediaDir, "vars.fd"))
	}
	if _, e := os.Stat(filepath.Join(dir, "seed.iso")); e == nil {
		a = append(a, "--seed", filepath.Join(mediaDir, "seed.iso"))
	}
	return a
}

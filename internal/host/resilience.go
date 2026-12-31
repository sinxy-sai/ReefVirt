package host

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Linux exports the process aggregate (including exited worker threads)
// through /proc/PID/stat. The schedstat file describes a single task.
var ticks = func() uint64 {
	b, _ := os.ReadFile("/proc/self/auxv")
	width := strconv.IntSize / 8
	word := func(b []byte) uint64 {
		if width == 8 {
			return binary.NativeEndian.Uint64(b)
		}
		return uint64(binary.NativeEndian.Uint32(b))
	}
	for len(b) >= width*2 {
		if word(b) == 17 && word(b[width:]) != 0 {
			return word(b[width:])
		}
		b = b[2*width:]
	}
	return 100
}()

func processCPU(pid int) uint64 {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return cpuTime(string(b), ticks)
}
func cpuTime(line string, hz uint64) uint64 {
	i := strings.LastIndexByte(line, ')')
	if i < 0 || hz == 0 {
		return 0
	}
	f := strings.Fields(line[i+1:])
	if len(f) < 13 {
		return 0
	}
	a, e := strconv.ParseUint(f[11], 10, 64)
	if e != nil {
		return 0
	}
	b, e := strconv.ParseUint(f[12], 10, 64)
	if e != nil {
		return 0
	}
	n := a + b
	return n/hz*1e9 + n%hz*1e9/hz
}

// After provisioning only the private disk is needed, unless boot still
// uses a kernel or an inserted installer.
func needsSource(d Definition, dir string) bool {
	if !d.media() {
		return true
	}
	if filepath.Ext(d.Image) != ".iso" {
		return false
	}
	_, e := os.Stat(filepath.Join(dir, "ejected"))
	return e != nil
}
func (h *Host) bootMedia(d Definition, dir string) error {
	if needsSource(d, dir) {
		if e := h.checkImage(d); e != nil {
			return e
		}
		return h.verifySource(d)
	}
	if h.QEMU == "" {
		return errors.New("QEMU unavailable")
	}
	return nil
}
func (h *Host) quarantine(kind, id string) {
	h.faults = append(h.faults, kind+"/"+id)
}

// The host lock serializes cancellation with definition. Preserve the
// negative decision across restarts so a delayed POST cannot resurrect it.
func (h *Host) cancelReservation(id string) (any, int, error) {
	if !name.MatchString(id) || !strings.HasPrefix(id, "vm-") || len(h.faults) > 0 || h.machines[id] != nil {
		return nil, 409, errors.New("not safe to cancel")
	}
	if _, err := os.Lstat(h.path(id, "")); !os.IsNotExist(err) {
		return nil, 409, errors.New("domain path not clear")
	}
	dir := filepath.Join(h.Root, ".cancelled")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, 500, err
	}
	if err := writeMetadata(dir, id, true); err != nil {
		return nil, 500, err
	}
	for _, p := range []string{dir, h.Root} {
		f, e := os.Open(p)
		if e != nil {
			return nil, 500, e
		}
		e = f.Sync()
		f.Close()
		if e != nil {
			return nil, 500, e
		}
	}
	return map[string]string{"cancelled": id}, 200, nil
}
func (h *Host) maintain(mode string) (any, int, error) {
	switch mode {
	case "drain":
		if e := writeMetadata(h.Root, ".maintenance", true); e != nil {
			return nil, 500, e
		}
		h.maintenance = true
	case "activate":
		if e := os.Remove(filepath.Join(h.Root, ".maintenance")); e != nil && !os.IsNotExist(e) {
			return nil, 500, e
		}
		h.maintenance = false
	default:
		return nil, 400, errors.New("expected drain or activate")
	}
	return h.report(), 200, nil
}

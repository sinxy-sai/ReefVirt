package host

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Bind individual guest files, never the agent's control directory.
func (h *Host) jailArgs(d *domain, dir string, args []string) ([]string, error) {
	if !d.x86() || h.GuestServices || h.CgroupRoot == "" || h.filters == nil || d.Ingress != nil || !filepath.IsAbs(h.QEMU) || !filepath.IsAbs(h.Binary) {
		return nil, errors.New("jail requires absolute x86 tools, cgroups, LAN filters and no host forwards or guest sockets")
	}
	b := isolationBase()
	if h.Accel != "tcg" {
		b = append(b, "--dev-bind-try", "/dev/kvm", "/dev/kvm")
	}
	bind := func(opt, p string) { b = append(b, opt, p, p) }
	for _, p := range []string{h.Binary, h.QEMU} {
		if !strings.HasPrefix(p, "/usr/") {
			bind("--ro-bind", p)
		}
	}
	if needsSource(d.Definition, dir) {
		bind("--ro-bind", filepath.Join(h.Images, d.Image))
		if !d.media() {
			bind("--ro-bind", filepath.Join(h.Images, d.initrd()))
		}
	}
	if d.UEFI {
		bind("--ro-bind", h.Firmware)
		bind("--bind", filepath.Join(dir, "vars.fd"))
	}
	p := filepath.Join(dir, "seed.iso")
	if _, e := os.Stat(p); e == nil {
		bind("--ro-bind", p)
	}
	bind("--bind", filepath.Join(dir, "disk.raw"))
	for _, id := range h.disks(d.ID) {
		bind("--bind", h.volumePath(id, "disk.raw"))
	}
	b = append(b, "--chdir", dir, "--", h.Binary, "--sandbox")
	return append(b, args...), nil
}
func (h *Host) prepareCommand(d *domain, dir string, args []string, incoming bool) (*exec.Cmd, error) {
	if !h.Jail {
		return exec.Command(h.Binary, args...), nil
	}
	if incoming {
		return nil, errors.New("live migration unavailable in jail mode")
	}
	b, e := h.jailArgs(d, dir, args)
	if e != nil {
		return nil, e
	}
	cmd := exec.Command("bwrap", b...)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	return cmd, nil
}

func isolationBase() []string {
	return []string{"--clearenv", "--setenv", "PATH", "/usr/bin:/bin", "--setenv", "HOME", "/tmp", "--unshare-all", "--die-with-parent", "--new-session", "--cap-drop", "ALL", "--ro-bind", "/usr", "/usr", "--ro-bind-try", "/lib", "/lib", "--ro-bind-try", "/lib64", "/lib64", "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"}
}

// The staging directory is private and unpublished. Converters have no
// view of other domains, management sockets, or the rest of the image store.
func (h *Host) provisionTool(d Definition, dir, src, tool string, args ...string) error {
	if !h.Jail {
		return exec.Command(tool, args...).Run()
	}
	if h.CgroupRoot == "" || !filepath.IsAbs(dir) || src != "" && !filepath.IsAbs(src) {
		return errors.New("expected private absolute paths and cgroup")
	}
	b := isolationBase()
	b = append(b, "--bind", dir, dir, "--chdir", dir)
	if src != "" {
		b = append(b, "--ro-bind", src, src)
	}
	b = append(b, "--", "/usr/bin/"+tool)
	cmd := exec.Command("bwrap", append(b, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cleanup, e := h.confinedStart(cmd, &domain{View: View{Definition: d}})
	defer cleanup()
	if e != nil {
		return e
	}
	return cmd.Wait()
}

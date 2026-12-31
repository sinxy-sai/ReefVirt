package host

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (c *Config) profileDefaults() error {
	if c.Machine == "" {
		c.Machine = "pc"
	}
	if c.CPUModel == "" {
		c.CPUModel = "qemu64"
	}
	if c.Nodes == 0 {
		c.Nodes = 1
	}
	if c.MigrationTimeout == 0 {
		c.MigrationTimeout = 23 * time.Second
	}
	if c.MigrationTimeout < 20*time.Second || c.MigrationTimeout > 4*time.Minute {
		return errors.New("migration timeout must be 20s to 4m")
	}
	valid := regexp.MustCompile("^[a-zA-Z0-9_.-]{1,64}$")
	if !valid.MatchString(c.CPUModel) || !valid.MatchString(c.Machine) || (c.CPUModel == "host" && c.Accel != "kvm") || c.Nodes < 1 || c.Nodes > 16 || c.IOPS < 0 || c.IOPS > 10000000 {
		return errors.New("invalid CPU, NUMA, machine or disk profile")
	}
	if c.HugePages != "" && (!filepath.IsAbs(c.HugePages) || strings.Contains(c.HugePages, ",") || c.Jail) {
		return errors.New("hugetlbfs directory requires an absolute path and non-jail mode")
	}
	return nil
}
func (h *Host) hardwareArgs(d *domain) ([]string, error) {
	if !d.x86() {
		return nil, nil
	}
	if d.CPUs%h.Nodes != 0 || d.Memory%h.Nodes != 0 {
		return nil, errors.New("guest CPUs and memory must divide evenly across NUMA nodes")
	}
	var args []string
	add := func(k, v string) { args = append(args, "--"+k, v) }
	if h.Nodes > 1 {
		add("numa-nodes", strconv.Itoa(h.Nodes))
	}
	if h.CPUModel != "qemu64" {
		add("cpu-model", h.CPUModel)
	}
	if h.Machine != "pc" {
		add("machine", h.Machine)
	}
	if h.PinCPUs != "" {
		add("pin-cpus", h.PinCPUs)
	}
	if h.HugePages != "" {
		add("hugepages", h.HugePages)
	}
	if h.IOPS > 0 {
		add("disk-iops", strconv.Itoa(h.IOPS))
	}
	return args, nil
}

type compatibility struct {
	Isolation              [32]byte
	CPU, Machine, Firmware string
	Nodes, IOPS            int
	GuestServices          bool
	Qemu                   struct {
		Qemu    struct{ Major, Minor, Micro int }
		Package string
	}
}

func (h *Host) compatibility(d *domain) (compatibility, error) {
	c := compatibility{CPU: h.CPUModel, Machine: h.Machine, Nodes: h.Nodes, IOPS: h.IOPS, GuestServices: h.GuestServices}
	c.Isolation = h.isolation(d.Definition)
	if h.CPUModel == "host" {
		return c, errors.New("choose a portable CPU model before migration")
	}
	if d.UEFI {
		var err error
		c.Firmware, err = digest(h.Firmware)
		if err != nil {
			return c, err
		}
	}
	if err := d.proc.qmp.run("query-version", nil, &c.Qemu); err != nil {
		return c, fmt.Errorf("read QEMU version: %w", err)
	}
	return c, nil
}

// A compatible CPU alone is not sufficient. Migrations must retain
// the same project-specific network and process protection settings.
func (h *Host) isolation(d Definition) [32]byte {
	p, enrolled := h.filters[d.Project+"/"+d.Network]
	b, _ := json.Marshal(struct {
		Policy                                                     networkPolicy
		Enrolled, Filtered, DHCP, Jail, Namespaces, Limits, Fenced bool
		Catalog                                                    string
	}{p, enrolled, h.filters != nil, h.LocalDHCP, h.Jail, h.PrivateNS, h.CgroupRoot != "", h.RequireEpoch, h.catalogID})
	return sha256.Sum256(b)
}

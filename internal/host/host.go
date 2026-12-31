// Package host owns virtual machines and exclusive access to a state directory.
// HTTP handlers serialize transitions. Console pumps and the network switch
// have their own locks so a full guest pipe never blocks process reaping.
package host

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Config struct {
	Catalog, CatalogKey                   string
	RequireCapacity                       bool
	capacityHash                          [32]byte
	allocation                            allocation
	CPUModel, Machine, PinCPUs, HugePages string
	Nodes, IOPS                           int
	MigrationTimeout                      time.Duration
	Zone                                  string
	VCPUs                                 int
	LocalDHCP                             bool
	PolicyFile                            string
	Jail                                  bool
	RequireEpoch                          bool
	CgroupRoot                            string
	PrivateNS                             bool
	BackupDir                             string
	Pool, PoolID                          string
	RemoteFile                            string
	GuestServices                         bool
	Firmware, Vars                        string
	Fabric, Mesh                          string
	Root, Images, Binary, QEMU, Accel     string
	Memory, Slots, Storage                int
}
type Definition struct {
	RequireKVM  bool     `json:"requireKVM,omitempty"`
	ImageDigest string   `json:"imageSHA256,omitempty"`
	LAN         *lanSpec `json:"lan,omitempty"`
	FixedIP     string   `json:"fixedIP,omitempty"`
	UEFI        bool     `json:"uefi,omitempty"`
	Seed        *Seed    `json:"seed,omitempty"`
	CPUs        int      `json:"cpus,omitempty"`
	ID          string   `json:"id"`
	Project     string   `json:"project"`
	Name        string   `json:"name"`
	Image       string   `json:"image"`
	Network     string   `json:"network"`
	Memory      int      `json:"memoryMiB"`
	Disk        int      `json:"diskMiB"`
}
type View struct {
	Ingress     *Ingress `json:"ingress,omitempty"`
	AutoRecover bool     `json:"autoRecover,omitempty"`
	Desired     bool     `json:"desiredRunning,omitempty"`
	Accelerator string   `json:"accelerator,omitempty"`
	Definition
	State    string `json:"state"`
	PID      int    `json:"pid,omitempty"`
	Started  int64  `json:"started,omitempty"`
	Created  int64  `json:"created"`
	Snapshot bool   `json:"snapshot"`
	Error    string `json:"error,omitempty"`
	CPU      uint64 `json:"cpuNs"`
	Tx       uint64 `json:"txBytes"`
	Rx       uint64 `json:"rxBytes"`
}
type domain struct {
	View
	failures int
	proc     *process
	log      console
}
type Host struct {
	trusted       map[string]string
	catalogID     string
	filters       map[string]networkPolicy
	epoch         uint64
	faults        []string
	maintenance   bool
	unsafeVolumes bool
	tunnels       sync.Map
	remote        *Remote
	Config
	mu       sync.Mutex
	volumes  map[string]Volume
	machines map[string]*domain
	lan      bridge
	lock     *os.File
	closing  bool
}

var name = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)
var imageName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,80}\.(bin|linux|x86|qcow2|iso|raw)$`)

func validate(d Definition) error {
	if !name.MatchString(d.ID) || !name.MatchString(d.Project) ||
		!name.MatchString(d.Name) || !name.MatchString(d.Network) || !imageName.MatchString(d.Image) {
		return errors.New("invalid identifier or image name")
	}
	if d.CPUs < 0 || d.CPUs > 16 || (!d.x86() && d.CPUs > 1) || (d.x86() && d.Memory < 128) {
		return errors.New("unsupported vCPU or memory configuration")
	}
	if d.Memory < 2 || d.Memory > 16384 || d.Disk < 1 || d.Disk > 2097152 || (!d.x86() && (d.Memory > 512 || d.Disk > 1024 || d.Seed != nil || d.UEFI)) {
		return errors.New("memory or disk size out of range")
	}
	return nil
}
func Open(cfg Config) (*Host, error) {
	if cfg.Jail && (cfg.GuestServices || cfg.PolicyFile == "" || cfg.CgroupRoot == "" || cfg.QEMU == "") {
		return nil, errors.New("jail requires cgroup root, LAN policy, QEMU and no guest services")
	}
	if e := checkDelegation(cfg.CgroupRoot); e != nil {
		return nil, e
	}
	if cfg.RequireCapacity && cfg.PoolID == "" {
		return nil, errors.New("pool capacity requires shared storage")
	}
	var poolErr error
	cfg.allocation, cfg.capacityHash, poolErr = cfg.capacity()
	if poolErr != nil {
		return nil, poolErr
	}
	if err := cfg.checkPool(); err != nil {
		return nil, err
	}
	if cfg.Accel == "" {
		cfg.Accel = "auto"
	}
	if cfg.Accel != "auto" && cfg.Accel != "tcg" && cfg.Accel != "kvm" {
		return nil, errors.New("invalid accelerator")
	}
	if err := cfg.profileDefaults(); err != nil {
		return nil, err
	}
	if cfg.VCPUs < 0 || cfg.Zone != "" && !name.MatchString(cfg.Zone) || cfg.Slots < 1 || cfg.Memory < 2 || cfg.Storage < 1 {
		return nil, errors.New("invalid pool capacity")
	}
	if err := os.MkdirAll(cfg.Root, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(cfg.Root, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, errors.New("state already in use")
	}
	h := &Host{Config: cfg, machines: map[string]*domain{}, lock: lock}
	if _, e := os.Lstat(filepath.Join(h.Root, ".maintenance")); e == nil {
		h.maintenance = true
	} else if !os.IsNotExist(e) {
		lock.Close()
		return nil, e
	}
	if err = h.loadCatalog(); err != nil {
		lock.Close()
		return nil, err
	}
	if err = h.loadPolicy(); err != nil {
		lock.Close()
		return nil, err
	}
	if err = h.loadEpoch(); err != nil {
		lock.Close()
		return nil, err
	}
	if cfg.RemoteFile != "" {
		h.remote, err = remoteConfig(cfg.RemoteFile, h.Root)
		if err != nil {
			lock.Close()
			return nil, err
		}
	}
	entries, err := os.ReadDir(h.Root)
	if err != nil {
		lock.Close()
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || !name.MatchString(e.Name()) {
			continue
		}
		var v View
		data, err := os.ReadFile(h.path(e.Name(), "domain.json"))
		if err != nil || json.Unmarshal(data, &v) != nil || validate(v.Definition) != nil || v.ID != e.Name() {
			h.quarantine("domain", e.Name())
			continue
		}
		if v.CPUs == 0 {
			v.CPUs = 1
		}
		if v.Ingress != nil && (!v.x86() || !v.Ingress.valid()) {
			h.quarantine("ingress", e.Name())
			continue
		}
		v = View{Ingress: v.Ingress, Definition: v.Definition, Created: v.Created, State: "stopped", AutoRecover: v.AutoRecover, Desired: v.AutoRecover && v.Desired}
		_, err = os.Stat(h.path(v.ID, "checkpoint.raw"))
		v.Snapshot = err == nil
		h.machines[v.ID] = &domain{View: v}
	}
	if err = h.loadVolumes(); err != nil {
		lock.Close()
		return nil, err
	}
	if cfg.allocation.Limit > 0 && h.usage().UsedDisk > h.Storage {
		lock.Close()
		return nil, errors.New("existing disks exceed assigned pool budget")
	}
	if cfg.Mesh != "" {
		if cfg.Fabric != "" {
			lock.Close()
			return nil, errors.New("choose either local fabric or TLS mesh")
		}
		if err = h.lan.openMesh(cfg.Mesh); err != nil {
			lock.Close()
			return nil, err
		}
	}
	if cfg.Fabric != "" {
		if err = h.lan.connect(cfg.Fabric, cfg.Root); err != nil {
			lock.Close()
			return nil, err
		}
	}
	h.mu.Lock()
	for _, d := range h.machines {
		if !h.maintenance && d.Desired && !h.unsafeVolumes {
			if err := h.start(d); err != nil {
				h.retry(d, err)
			}
		}
	}
	h.mu.Unlock()
	return h, nil
}
func (h *Host) path(id, file string) string { return filepath.Join(h.Root, id, file) }
func (h *Host) images() []string {
	list := []string{}
	entries, _ := os.ReadDir(h.Images)
	for _, e := range entries {
		if h.trusted != nil && h.trusted[e.Name()] == "" {
			continue
		}
		if imageName.MatchString(e.Name()) && e.Type().IsRegular() {
			if (Definition{Image: e.Name()}).x86() && h.checkImage(Definition{Image: e.Name(), Memory: 512}) != nil {
				continue
			}
			list = append(list, e.Name())
		}
	}
	return list
}
func (d Definition) x86() bool      { return d.media() || strings.HasSuffix(d.Image, ".x86") }
func (d Definition) initrd() string { return strings.TrimSuffix(d.Image, ".x86") + ".initrd" }
func (h *Host) checkImage(d Definition) error {
	info, err := os.Lstat(filepath.Join(h.Images, d.Image))
	if d.media() {
		if h.QEMU == "" || err != nil || !info.Mode().IsRegular() || info.Size() < 4 {
			return errors.New("missing disk image or QEMU")
		}
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() < 4 || info.Size() > int64(d.Memory<<20)-65536 {
		return errors.New("unavailable image or insufficient RAM")
	}
	if d.x86() {
		ram, err := os.Lstat(filepath.Join(h.Images, d.initrd()))
		if h.QEMU == "" || err != nil || !ram.Mode().IsRegular() || ram.Size() < 4 || ram.Size()+info.Size() >= int64(d.Memory<<20) {
			return errors.New("QEMU or matching initrd unavailable")
		}
	}
	return nil
}

type Report struct {
	CatalogID    string   `json:"catalogSHA256,omitempty"`
	PoolLimit    int64    `json:"poolLimitMiB,omitempty"`
	PoolReserved int64    `json:"poolReserveMiB,omitempty"`
	PoolAssigned int64    `json:"poolAssignedMiB,omitempty"`
	Zone         string   `json:"zone,omitempty"`
	KVM          bool     `json:"kvm,omitempty"`
	CPU          int      `json:"vcpus,omitempty"`
	UsedCPU      int      `json:"usedVcpus,omitempty"`
	LocalDHCP    bool     `json:"localDHCP,omitempty"`
	DigestCheck  bool     `json:"digestCheck"`
	PortFilter   bool     `json:"portFilter,omitempty"`
	Maintenance  bool     `json:"maintenance,omitempty"`
	Faults       []string `json:"faults,omitempty"`
	Pool         string   `json:"pool,omitempty"`
	PoolID       string   `json:"poolId,omitempty"`
	Fabric       string   `json:"fabric,omitempty"`
	Volumes      []Volume `json:"volumes"`
	Memory       int      `json:"memoryMiB"`
	Slots        int      `json:"slots"`
	Storage      int      `json:"storageMiB"`
	UsedRAM      int      `json:"usedMiB"`
	UsedSlots    int      `json:"usedSlots"`
	UsedDisk     int      `json:"usedDiskMiB"`
	Images       []string `json:"images"`
	Domains      []View   `json:"domains"`
}

func (h *Host) usage() Report {
	r := Report{Memory: h.Memory, Slots: h.Slots, Storage: h.Storage, Domains: []View{}}
	for _, v := range h.volumes {
		r.UsedDisk += v.Disk
	}
	for _, d := range h.machines {
		r.UsedDisk += d.Disk
		if d.Snapshot {
			r.UsedDisk += d.Disk
		}
		if d.proc != nil {
			r.UsedRAM += d.Memory
			r.UsedCPU += max(1, d.CPUs)
			r.UsedSlots++
		}
	}
	return r
}
func (h *Host) report() Report {
	r := h.usage()
	r.CatalogID = h.catalogID
	r.Zone = h.Zone
	r.KVM = h.kvm()
	r.CPU = h.VCPUs
	r.LocalDHCP = h.LocalDHCP
	r.DigestCheck = true
	r.PortFilter = h.filters != nil
	r.Maintenance = h.maintenance
	r.Faults = h.faults
	r.PoolLimit = h.allocation.Limit
	r.PoolReserved = h.allocation.Reserve
	for _, limit := range h.allocation.Nodes {
		r.PoolAssigned += limit
	}
	r.Pool = h.Pool
	r.PoolID = h.PoolID
	r.Storage = h.diskBudget()
	r.Images = h.images()
	if h.lan.fabric != nil {
		r.Fabric = h.lan.fabric.id
	}
	if h.lan.mesh != nil {
		r.Fabric = "tls-" + h.lan.mesh.name
	}
	r.Volumes = []Volume{}
	for _, v := range h.volumes {
		r.Volumes = append(r.Volumes, v)
	}
	sort.Slice(r.Volumes, func(i, j int) bool { return r.Volumes[i].ID < r.Volumes[j].ID })
	for _, d := range h.machines {
		r.Domains = append(r.Domains, d.view())
	}
	sort.Slice(r.Domains, func(i, j int) bool { return r.Domains[i].ID < r.Domains[j].ID })
	return r
}

func (h *Host) define(spec Definition) (*domain, error) {
	if h.maintenance || len(h.faults) > 0 {
		return nil, errors.New("repair quarantined resources before allocating")
	}
	if spec.CPUs == 0 {
		spec.CPUs = 1
	}
	if err := validate(spec); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(h.Root, ".cancelled", spec.ID)); !os.IsNotExist(err) {
		return nil, errors.New("cancelled or unreadable reservation")
	}
	if h.machines[spec.ID] != nil {
		return nil, errors.New("ID already defined")
	}
	for _, d := range h.machines {
		if spec.Project == d.Project && strings.EqualFold(spec.Name, d.Name) {
			return nil, errors.New("name already in use")
		}
	}
	if _, err := h.guard(spec); err != nil {
		return nil, err
	}
	if err := h.checkImage(spec); err != nil {
		return nil, err
	}
	if err := h.verifySource(spec); err != nil {
		return nil, err
	}
	if spec.RequireKVM && (!spec.x86() || !h.kvm()) {
		return nil, errors.New("KVM unavailable")
	}
	if spec.Memory > h.Memory || h.usage().UsedDisk+spec.Disk > h.diskBudget() {
		return nil, errors.New("pool capacity exceeded")
	}
	d := &domain{View: View{Definition: spec, Created: time.Now().Unix(), State: "stopped"}}
	dir, err := os.MkdirTemp(h.Root, ".creating-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = h.provision(dir, spec); err != nil {
		return nil, err
	}
	d.Seed = nil
	data, err := json.MarshalIndent(d.View, "", "  ")
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(dir, "domain.json"), data, 0600); err != nil {
		return nil, err
	}
	if err = os.Rename(dir, h.path(d.ID, "")); err != nil {
		return nil, err
	}
	h.machines[d.ID] = d
	return d, nil
}

func (h *Host) remove(d *domain) error {
	if h.unsafeVolumes {
		return errors.New("repair volume metadata first")
	}
	if d.Ingress != nil {
		return errors.New("release floating address before deletion")
	}
	if h.attached(d.ID) != "" {
		return errors.New("detach volume before deleting domain")
	}
	if d.proc != nil {
		return errors.New("stop the domain before removing it")
	}
	lock, err := h.lockDisk(d)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if lock != nil {
		defer lock.Close()
	}
	path := h.path(d.ID, "")
	trash := h.path(".removing-"+d.ID, "")
	if err := os.Rename(path, trash); err != nil {
		return err
	}
	delete(h.machines, d.ID)
	return os.RemoveAll(trash)
}

func checkDiskAt(d *domain, dir string) error {
	info, err := os.Lstat(filepath.Join(dir, "disk.raw"))
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(d.Disk)<<20 {
		return errors.New("missing data disk or unexpected size")
	}
	return nil
}

// Also coordinate with independently running MinnowVM processes. A domain's
// in-memory state alone does not prove that the file is idle.
func (h *Host) lockDisk(d *domain) (*os.File, error) {
	f, err := os.OpenFile(h.path(d.ID, "disk.raw"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("disk is in use")
	}
	return f, nil
}

func (h *Host) discardSnapshot(d *domain) error {
	if d.proc != nil {
		return errors.New("stop the domain before discarding a snapshot")
	}
	if !d.Snapshot {
		return errors.New("no checkpoint")
	}
	if err := os.Remove(h.path(d.ID, "checkpoint.raw")); err != nil {
		return err
	}
	d.Snapshot = false
	return nil
}

func (h *Host) checkpoint(d *domain, restore bool) error {
	if d.proc != nil {
		return errors.New("disk operations require a stopped domain")
	}
	if restore && !d.Snapshot {
		return errors.New("no checkpoint")
	}
	if !restore && !d.Snapshot && h.usage().UsedDisk+d.Disk > h.diskBudget() {
		return errors.New("storage pool full")
	}
	disk, err := h.lockDisk(d)
	if err != nil && !(restore && errors.Is(err, os.ErrNotExist)) {
		return err
	}
	if disk != nil {
		defer disk.Close()
	}
	in, dst := disk, h.path(d.ID, "checkpoint.raw")
	if restore {
		in, err = os.OpenFile(dst, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer in.Close()
		dst = h.path(d.ID, "disk.raw")
	}
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(d.Disk)<<20 {
		return errors.New("cannot copy invalid disk or snapshot")
	}
	tmp, err := os.CreateTemp(h.path(d.ID, ""), ".copy-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := tmp.ReadFrom(in)
	if err == nil && n != int64(d.Disk)<<20 {
		err = errors.New("incomplete disk copy")
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(tmp.Name(), dst); err == nil {
		d.Snapshot = true
	}
	return err
}

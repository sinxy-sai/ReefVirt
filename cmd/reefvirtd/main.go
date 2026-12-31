package main

import (
	"context"
	"flag"
	"github.com/sinxy-sai/ReefVirt/internal/host"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func absolute(s string) string {
	p, err := filepath.Abs(s)
	if err != nil {
		log.Fatal(err)
	}
	return p
}
func main() {
	var c host.Config
	flag.StringVar(&c.Catalog, "catalog", "", "signed image manifest path")
	flag.StringVar(&c.CatalogKey, "catalog-key", "", "trusted Ed25519 public key PEM")
	flag.BoolVar(&c.RequireCapacity, "require-capacity", false, "require shared pool capacity manifest")
	flag.StringVar(&c.CPUModel, "cpu-model", "qemu64", "guest CPU model")
	flag.StringVar(&c.Machine, "machine", "pc", "PC machine version")
	flag.StringVar(&c.PinCPUs, "pin-cpus", "", "physical CPUs available to each x86 process")
	flag.StringVar(&c.HugePages, "hugepages", "", "hugetlbfs directory")
	flag.IntVar(&c.Nodes, "numa-nodes", 1, "guest NUMA nodes")
	flag.IntVar(&c.IOPS, "disk-iops", 0, "maximum guest system disk IOPS")
	flag.DurationVar(&c.MigrationTimeout, "migration-timeout", 23*time.Second, "QEMU transfer timeout, 20s to 4m")
	flag.StringVar(&c.Zone, "zone", "", "availability zone")
	flag.IntVar(&c.VCPUs, "vcpus", 0, "CPU allocation budget (zero means unlimited)")
	flag.BoolVar(&c.LocalDHCP, "local-dhcp", false, "answer leases directly on guest ports")
	flag.StringVar(&c.PolicyFile, "lan-policy", "", "per-network IPv4 and MAC filters")
	flag.BoolVar(&c.Jail, "jail", false, "require bubblewrap, isolated networking and cgroup limits")
	flag.BoolVar(&c.RequireEpoch, "require-epoch", false, "require monotonic controller revision for writes")
	flag.StringVar(&c.Root, "state", "state", "private state directory (also holds reef.sock)")
	flag.StringVar(&c.Images, "images", "images", "directory of trusted *.bin and *.linux images")
	flag.StringVar(&c.Binary, "vm", "minnowvm", "MinnowVM executable")
	flag.StringVar(&c.QEMU, "qemu", "", "optional qemu-system-x86_64 executable")
	flag.StringVar(&c.Accel, "accel", "auto", "auto, kvm or tcg")
	flag.StringVar(&c.Mesh, "mesh", "", "optional JSON configuration for mutually authenticated node links")
	flag.StringVar(&c.Fabric, "fabric", "", "private directory for a shared L2 fabric")
	flag.IntVar(&c.Memory, "memory", 1024, "pool size in MiB")
	flag.IntVar(&c.Storage, "storage", 4096, "logical storage in MiB")
	flag.IntVar(&c.Slots, "slots", 8, "active machines")
	flag.StringVar(&c.Firmware, "uefi-code", "", "OVMF code")
	flag.StringVar(&c.Vars, "uefi-vars", "", "OVMF variables template")
	flag.BoolVar(&c.GuestServices, "guest-services", false, "private VNC and QEMU guest agent sockets")
	flag.StringVar(&c.RemoteFile, "remote", "", "private mTLS management JSON")
	flag.StringVar(&c.Pool, "pool", "local", "local, nfs, cephfs or posix")
	flag.StringVar(&c.PoolID, "pool-id", "", "expected .reef-pool identity")
	flag.StringVar(&c.BackupDir, "backups", "", "private absolute path for raw exports")
	flag.StringVar(&c.CgroupRoot, "cgroup-root", "", "delegated cgroup v2 subtree")
	flag.BoolVar(&c.PrivateNS, "private-ns", false, "isolate guest PID, IPC, UTS and mount namespaces")
	runtime := flag.Bool("runtime", false, "own guests on the private runtime socket")
	front := flag.Bool("gateway", false, "serve only a replaceable local management gateway")
	flag.Parse()
	syscall.Umask(0077)
	if *front {
		if *runtime || c.RemoteFile != "" {
			log.Fatal("configure remote peers on the runtime")
		}
		if err := gateway(absolute(c.Root)); err != nil {
			log.Fatal(err)
		}
		return
	}
	if c.Firmware != "" && c.Vars != "" {
		c.Firmware = absolute(c.Firmware)
		c.Vars = absolute(c.Vars)
	}
	exe, err := exec.LookPath(c.Binary)
	if err != nil {
		log.Fatal(err)
	}
	c.Root = absolute(c.Root)
	c.Images = absolute(c.Images)
	if c.Fabric != "" {
		c.Fabric = absolute(c.Fabric)
	}
	c.Binary = absolute(exe)
	if c.QEMU != "" {
		q, err := exec.LookPath(c.QEMU)
		if err != nil {
			log.Fatal(err)
		}
		c.QEMU = absolute(q)
	}
	syscall.Umask(0077)
	if _, err := os.ReadDir(c.Images); err != nil {
		log.Fatal(err)
	}
	h, err := host.Open(c)
	if err != nil {
		log.Fatal(err)
	}
	defer h.Close()
	sock := filepath.Join(c.Root, "reef.sock")
	if *runtime {
		sock = filepath.Join(c.Root, "runtime.sock")
	}
	if info, err := os.Lstat(sock); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err = os.Remove(sock); err != nil {
			log.Fatal(err)
		}
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		log.Fatal(err)
	}
	s := http.Server{Handler: h.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Minute, WriteTimeout: 31 * time.Minute, IdleTimeout: 60 * time.Second}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	go func() { <-ctx.Done(); s.Close() }()
	if c.RemoteFile != "" {
		if err := h.ServeRemote(&s); err != nil {
			log.Fatal(err)
		}
	}
	log.Println("ReefVirt listening on", sock)
	if err = s.Serve(ln); err != http.ErrServerClosed {
		log.Print(err)
	}
}

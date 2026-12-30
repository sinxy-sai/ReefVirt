package host

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func config(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "test.bin"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	return Config{Root: filepath.Join(dir, "state"), Images: dir, Slots: 4, Memory: 64, Storage: 64, Binary: "/missing"}
}
func serve(t *testing.T, c Config) *Host {
	t.Helper()
	h, err := Open(c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}
func call(t *testing.T, h *Host, method, path, body string, want int) string {
	t.Helper()
	r := httptest.NewRequest(method, "/v1/"+path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: status %d, want %d, %s", method, path, w.Code, want, w.Body)
	}
	return w.Body.String()
}
func spec(id, project, img string) string {
	data, _ := json.Marshal(Definition{ID: id, Name: id, Network: "lan", Project: project, Memory: 16, Disk: 1, Image: img})
	return string(data)
}
func TestLifecycle(t *testing.T) {
	c := config(t)
	h := serve(t, c)
	if _, err := Open(c); err == nil {
		t.Fatal("second writer")
	}
	for _, id := range []string{"../a", "", ".", "/etc", "a?x"} {
		call(t, h, "POST", "domains", spec(id, "team", "test.bin"), 409)
	}
	call(t, h, "POST", "domains", spec("a", "team", "../test.bin"), 409)
	call(t, h, "POST", "domains", spec("a", "team", "test.bin"), 201)
	call(t, h, "POST", "domains", spec("a", "team", "test.bin"), 409)
	for _, op := range []string{"pause", "resume", "stop", "restore", "start"} {
		call(t, h, "POST", "domains/a/"+op, "", 409)
	}
	call(t, h, "POST", "domains/a/snapshot", "", 200)
	disk := h.path("a", "disk.raw")
	if err := os.WriteFile(disk, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	h.Close()
	h = serve(t, c)
	call(t, h, "POST", "domains/a/restore", "", 200)
	data, err := os.ReadFile(disk)
	if err != nil || !bytes.Equal(data, make([]byte, 1<<20)) {
		t.Fatal("bad checkpoint")
	}
	call(t, h, "DELETE", "domains/a", "", 200)
	call(t, h, "GET", "domains/a", "", 404)
}

func until(t *testing.T, h *Host, id, part string) {
	t.Helper()
	end := time.Now().Add(35 * time.Second)
	for {
		body := call(t, h, "GET", "domains/"+id+"/console", "", 200)
		if strings.Contains(body, part) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no %q in %s", part, body)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
func TestVM(t *testing.T) {
	if os.Getenv("MINNOWVM") == "" {
		t.Skip("set MINNOWVM and IMAGES to run integration tests")
	}
	c := config(t)
	c.Binary = os.Getenv("MINNOWVM")
	c.Images = os.Getenv("IMAGES")
	c.Slots = 3
	h := serve(t, c)
	for _, id := range []string{"a", "b", "c", "d"} {
		project := "team"
		if id == "c" {
			project = "other"
		}
		call(t, h, "POST", "domains", spec(id, project, "harbor.bin"), 201)
		if id == "d" {
			call(t, h, "POST", "domains/d/start", "", 409)
			break
		}
		call(t, h, "POST", "domains/"+id+"/start", "", 200)
		until(t, h, id, "Data disk online")
	}
	call(t, h, "POST", "domains/a/console", `{"text":"@"}`, 200)
	until(t, h, "b", "[network] ping")
	if strings.Contains(call(t, h, "GET", "domains/c/console", "", 200), "ping") {
		t.Fatal("project isolation violated")
	}
	call(t, h, "DELETE", "domains/a", "", 409)
	call(t, h, "POST", "domains/a/snapshot", "", 409)
	for _, op := range []string{"pause", "resume", "restart"} {
		call(t, h, "POST", "domains/a/"+op, "", 200)
	}
	call(t, h, "POST", "domains/a/console", `{"text":"#"}`, 200)
	until(t, h, "a", " 2")
	call(t, h, "POST", "domains/a/stop", "", 200)
}

func TestImport(t *testing.T) {
	h := serve(t, config(t))
	call(t, h, "PUT", "images/x.exe", "abcd", 400)
	call(t, h, "PUT", "images/x.bin", "", 400)
	reply := call(t, h, "PUT", "images/x.bin", "abcd", 201)
	if !strings.Contains(reply, "88d4266fd4e6338d") {
		t.Fatalf("unexpected digest %s", reply)
	}
	call(t, h, "PUT", "images/x.bin", "second", 409)
	data, err := os.ReadFile(filepath.Join(h.Images, "x.bin"))
	if err != nil || string(data) != "abcd" {
		t.Fatal("existing file overwritten")
	}
}

func TestDiskLocksAndReclaim(t *testing.T) {
	c := config(t)
	c.Storage = 2
	h := serve(t, c)
	call(t, h, "POST", "domains", spec("a", "lab", "test.bin"), 201)
	call(t, h, "POST", "domains/a/snapshot", "", 200)
	call(t, h, "POST", "domains", spec("b", "lab", "test.bin"), 409)
	disk := h.path("a", "disk.raw")
	f, err := os.Open(disk)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"snapshot", "restore"} {
		call(t, h, "POST", "domains/a/"+op, "", 409)
	}
	call(t, h, "DELETE", "domains/a", "", 409)
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(disk, 512); err != nil {
		t.Fatal(err)
	}
	call(t, h, "POST", "domains/a/start", "", 409)
	call(t, h, "POST", "domains/a/snapshot", "", 409)
	call(t, h, "POST", "domains/a/restore", "", 200)
	call(t, h, "POST", "domains/a/discard-snapshot", "", 200)
	call(t, h, "POST", "domains/a/discard-snapshot", "", 409)
	if _, err = os.Stat(disk); err != nil {
		t.Fatal("live disk removed")
	}
	h.Close()
	h = serve(t, c)
	if h.report().UsedDisk != 1 || h.machines["a"].Snapshot {
		t.Fatal("snapshot quota not released on restart")
	}
	call(t, h, "POST", "domains", spec("b", "lab", "test.bin"), 201)
}

func TestBootRejection(t *testing.T) {
	bin := os.Getenv("MINNOWVM")
	if bin == "" {
		t.Skip("set MINNOWVM to exercise the boot protocol")
	}
	c := config(t)
	c.Binary = bin
	c.Slots = 1
	if err := os.WriteFile(filepath.Join(c.Images, "invalid.bin"), []byte{0, 0, 0, 0}, 0600); err != nil {
		t.Fatal(err)
	}
	h := serve(t, c)
	call(t, h, "POST", "domains", spec("bad", "lab", "invalid.bin"), 201)
	call(t, h, "POST", "domains/bad/start", "", 409)
	report := h.report()
	d := report.Domains[0]
	if d.State != "error" || d.PID != 0 || report.UsedSlots != 0 || report.UsedRAM != 0 {
		t.Fatalf("unconfirmed boot exposed as active: %+v", d)
	}
	if !strings.Contains(call(t, h, "GET", "domains/bad/console", "", 200), "unhandled trap") {
		t.Fatal("missing boot diagnostics")
	}
	call(t, h, "DELETE", "domains/bad", "", 200)
}

func TestConfirmation(t *testing.T) {
	for _, ack := range []byte{'R', 'X', 0} {
		a, b := net.Pipe()
		if ack != 0 {
			go b.Write([]byte{ack})
		}
		err := confirm(a, 'R', 100*time.Millisecond)
		a.Close()
		b.Close()
		if (err == nil) != (ack == 'R') {
			t.Fatalf("ack %q: %v", ack, err)
		}
	}
}

func TestVolumeSafety(t *testing.T) {
	c := config(t)
	h := serve(t, c)
	for _, id := range []string{"a", "b"} {
		call(t, h, "POST", "domains", spec(id, id, "test.bin"), 201)
	}
	call(t, h, "POST", "volumes", `{"id":"vol","name":"data","project":"a","diskMiB":63}`, 409)
	call(t, h, "POST", "volumes", `{"id":"vol","name":"data","project":"a","diskMiB":62}`, 201)
	call(t, h, "POST", "volumes/vol/attach", `{"instance":"b"}`, 409)
	call(t, h, "POST", "volumes/vol/attach", `{"instance":"a"}`, 200)
	h.Close()
	h = serve(t, c)
	if h.usage().UsedDisk != 64 {
		t.Fatal("volume not accounted for")
	}
	call(t, h, "DELETE", "volumes/vol", "", 409)
	call(t, h, "DELETE", "domains/a", "", 409)
	call(t, h, "POST", "volumes/vol/detach", `{"instance":"a"}`, 200)
	call(t, h, "DELETE", "volumes/vol", "", 200)
	if h.usage().UsedDisk != 2 {
		t.Fatal("quota not released")
	}
}

func TestX86(t *testing.T) {
	if os.Getenv("TEST_QEMU") == "" {
		t.Skip("set TEST_QEMU and X86_IMAGES")
	}
	c := config(t)
	c.Binary = os.Getenv("MINNOWVM")
	c.Images = os.Getenv("X86_IMAGES")
	c.QEMU = os.Getenv("TEST_QEMU")
	c.Memory = 512
	h := serve(t, c)
	call(t, h, "POST", "domains", `{"id":"pc","name":"pc","project":"a","network":"test","image":"debian.x86","cpus":2,"memoryMiB":256,"diskMiB":8}`, 201)
	call(t, h, "POST", "volumes", `{"id":"vol","name":"data","project":"a","diskMiB":8}`, 201)
	call(t, h, "POST", "volumes/vol/attach", `{"instance":"pc"}`, 200)
	reply := call(t, h, "POST", "domains/pc/start", "", 200)
	if !strings.Contains(reply, "accelerator") {
		t.Fatal(reply)
	}
	call(t, h, "POST", "volumes/vol/detach", `{"instance":"pc"}`, 409)
	for _, op := range []string{"pause", "resume"} {
		call(t, h, "POST", "domains/pc/"+op, "", 200)
	}
	until(t, h, "pc", "GUEST-READY x86_64 CPUs=2")
	call(t, h, "POST", "domains/pc/console", `{"text":"ls /dev/vd*\rip link\r"}`, 200)
	until(t, h, "pc", "/dev/vdb")
	until(t, h, "pc", "eth1:")
}

func TestRecovery(t *testing.T) {
	if os.Getenv("MINNOWVM") == "" {
		t.Skip("use make integration")
	}
	c := config(t)
	c.Images = os.Getenv("IMAGES")
	c.Binary = os.Getenv("MINNOWVM")
	h := serve(t, c)
	call(t, h, "POST", "domains", spec("a", "demo", "harbor.bin"), 201)
	call(t, h, "POST", "domains/a/migrate", `{"target":"/x/reef.sock"}`, 409)
	call(t, h, "POST", "domains/a/enable-recovery", "", 200)
	call(t, h, "POST", "domains/a/start", "", 200)
	until(t, h, "a", "Data disk online")
	h.mu.Lock()
	old := h.machines["a"].proc
	err := old.cmd.Process.Kill()
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	<-old.done
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		curr := h.machines["a"].proc
		h.mu.Unlock()
		if curr != nil && curr != old {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("failed to recover")
		}
		time.Sleep(25 * time.Millisecond)
	}
	until(t, h, "a", "Data disk online")
	h.Close()
	h = serve(t, c)
	until(t, h, "a", "Data disk online")
	call(t, h, "POST", "domains/a/stop", "", 200)
	h.Close()
	h = serve(t, c)
	if h.machines["a"].proc != nil || h.machines["a"].Desired {
		t.Fatal("restarted after operator stop")
	}
}

func TestIngressValidation(t *testing.T) {
	i := Ingress{IP: "127.0.0.2", Group: "web", Rules: []Rule{{"tcp", 18080, 80}, {"udp", 18080, 53}}}
	if !i.valid() {
		t.Fatal("refused valid rules")
	}
	for _, ip := range []string{"0.0.0.0", "255.255.255.255", "::1", "127.0.0.2\nquit"} {
		bad := i
		bad.IP = ip
		if bad.valid() {
			t.Fatal(ip)
		}
	}
	for _, rule := range []Rule{{"tcp", 18080, 8080}, {"http", 18880, 80}, {"tcp", 90, 22}, {"udp", 65536, 22}, {"udp", 3333, -1}} {
		bad := i
		bad.Rules = append(bad.Rules, rule)
		if bad.valid() {
			t.Fatal(rule)
		}
	}
}

func TestFabric(t *testing.T) {
	if os.Getenv("MINNOWVM") == "" {
		t.Skip("use make integration")
	}
	dir := t.TempDir()
	a := config(t)
	a.Binary = os.Getenv("MINNOWVM")
	a.Images = os.Getenv("IMAGES")
	a.Fabric = filepath.Join(dir, "fabric")
	b := a
	b.Root = filepath.Join(dir, "other")
	left, right := serve(t, a), serve(t, b)
	for id, project := range map[string]string{"b": "one", "c": "two"} {
		call(t, right, "POST", "domains", spec(id, project, "harbor.bin"), 201)
		call(t, right, "POST", "domains/"+id+"/start", "", 200)
		until(t, right, id, "Data disk online")
	}
	call(t, left, "POST", "domains", spec("a", "one", "harbor.bin"), 201)
	call(t, left, "POST", "domains/a/start", "", 200)
	until(t, left, "a", "Data disk online")
	left.lan.fabric.discover()
	call(t, left, "POST", "domains/a/console", `{"text":"@"}`, 200)
	until(t, right, "b", "[network] ping")
	if strings.Contains(call(t, right, "GET", "domains/c/console", "", 200), "ping") {
		t.Fatal("cross-project forwarding")
	}
}

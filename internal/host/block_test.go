package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHotVolumeAndBackup(t *testing.T) {
	if os.Getenv("TEST_QEMU") == "" {
		t.Skip("set TEST_QEMU, X86_IMAGES and MINNOWVM")
	}
	c := config(t)
	c.Memory = 512
	c.Images = os.Getenv("X86_IMAGES")
	c.QEMU = os.Getenv("TEST_QEMU")
	c.Binary = os.Getenv("MINNOWVM")
	c.BackupDir = t.TempDir()
	h := serve(t, c)
	call(t, h, "POST", "domains", `{"id":"vm","name":"pc","project":"p","network":"lan","memoryMiB":256,"diskMiB":4,"image":"debian.x86"}`, 201)
	for _, id := range []string{"one", "two"} {
		call(t, h, "POST", "volumes", `{"id":"`+id+`","name":"`+id+`","project":"p","diskMiB":4}`, 201)
	}
	call(t, h, "POST", "volumes/one/attach", `{"instance":"vm"}`, 200)
	call(t, h, "POST", "domains/vm/start", "", 200)
	until(t, h, "vm", "GUEST-READY")
	call(t, h, "POST", "volumes/two/hot-attach", `{"instance":"vm"}`, 200)
	call(t, h, "POST", "domains/vm/snapshot", "", 200)
	call(t, h, "POST", "domains/vm/backup", "", 200)
	files, _ := filepath.Glob(filepath.Join(c.BackupDir, "*.raw"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	call(t, h, "POST", "domains/vm/stop", "", 200)
	call(t, h, "POST", "domains/vm/restore", "", 200)
	if len(h.disks("vm")) != 2 {
		t.Fatal("lost attachments")
	}
}

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	base := t.TempDir()
	src := base + "/node"
	dst := base + "/saved"
	for _, file := range []string{".lock", "vm/disk.raw", "vm/vars.fd", "vm/seed.iso", "vm/domain.json", ".volumes/a/disk.raw", ".volumes/a/volume.json"} {
		path := src + "/" + file
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(file), 0600); e != nil {
			t.Fatal(e)
		}
	}
	f, err := os.Open(src + "/.lock")
	if err != nil {
		t.Fatal(err)
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil || archive("save", src, dst) == nil {
		t.Fatal("live archive")
	}
	f.Close()
	if e := archive("save", src, dst); e != nil {
		t.Fatal(e)
	}
	if e := archive("verify", dst, ""); e != nil {
		t.Fatal(e)
	}
	if e := archive("restore", dst, base+"/new"); e != nil {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(base + "/new/.volumes/a/disk.raw"); e != nil || string(b) != ".volumes/a/disk.raw" {
		t.Fatal("lost volume")
	}
	if e := os.WriteFile(dst+"/state/vm/disk.raw", []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if archive("restore", dst, base+"/bad") == nil {
		t.Fatal("accepted corruption")
	}
	if _, e := os.Stat(base + "/bad"); !os.IsNotExist(e) {
		t.Fatal("published incomplete restore")
	}
}

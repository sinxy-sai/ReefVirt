// reef-archive copies a cold node, including private disks, volume metadata,
// NVRAM, seeds, snapshots and recovery intent, into a verified directory.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type index struct {
	Version int
	Files   map[string]string
}

func transfer(src, dst string) (string, error) {
	in, e := os.Open(src)
	if e != nil {
		return "", e
	}
	defer in.Close()
	h := sha256.New()
	var target io.Writer = h
	var out *os.File
	if dst != "" {
		if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
			return "", e
		}
		out, e = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return "", e
		}
		defer out.Close()
		target = io.MultiWriter(h, out)
	}
	if _, e = io.Copy(target, in); e != nil {
		return "", e
	}
	if out != nil {
		if e = out.Sync(); e != nil {
			return "", e
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}
func archive(op, src, dst string) error {
	src, e := filepath.EvalSymlinks(src)
	if e != nil {
		return e
	}
	src, e = filepath.Abs(src)
	if e != nil {
		return e
	}
	idx := index{Version: 1, Files: map[string]string{}}
	if op == "save" {
		lock, e := os.Open(filepath.Join(src, ".lock"))
		if e != nil {
			return e
		}
		defer lock.Close()
		if e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
			return errors.New("stop runtime before backup")
		}
	} else if op == "verify" || op == "restore" {
		b, e := os.ReadFile(filepath.Join(src, "manifest.json"))
		if e != nil {
			return e
		}
		if json.Unmarshal(b, &idx) != nil || idx.Version != 1 || len(idx.Files) == 0 {
			return errors.New("invalid archive manifest")
		}
		src = filepath.Join(src, "state")
	} else {
		return errors.New("unknown archive operation")
	}
	var tmp, root string
	if op != "verify" {
		if dst == "" {
			return errors.New("new destination required")
		}
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			return errors.New("destination must not exist")
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(dst))
		if err != nil {
			return err
		}
		parent, err = filepath.Abs(parent)
		if err != nil {
			return err
		}
		if parent == src || strings.HasPrefix(parent, src+"/") {
			return errors.New("destination inside source")
		}
		tmp, e = os.MkdirTemp(parent, ".reef-stage-")
		if e != nil {
			return e
		}
		defer os.RemoveAll(tmp)
		root = tmp
		if op == "save" {
			root = filepath.Join(tmp, "state")
		}
	}
	e = filepath.WalkDir(src, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, file)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if root != "" {
				return os.MkdirAll(filepath.Join(root, rel), 0700)
			}
			return nil
		}
		if op == "save" && (d.Type()&os.ModeSocket != 0 || rel == ".lock" || rel == ".gateway.lock") {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected entry %s", rel)
		}
		to := ""
		if root != "" {
			to = filepath.Join(root, rel)
		}
		digest, err := transfer(file, to)
		if err != nil {
			return err
		}
		if op == "save" {
			idx.Files[rel] = digest
			return nil
		}
		if idx.Files[rel] != digest {
			return fmt.Errorf("checksum mismatch %s", rel)
		}
		delete(idx.Files, rel)
		return nil
	})
	if e != nil {
		return e
	}
	if op == "save" {
		if len(idx.Files) == 0 {
			return errors.New("empty state")
		}
		b, e := json.MarshalIndent(idx, "", "  ")
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(tmp, "manifest.json"), b, 0600); e != nil {
			return e
		}
	} else if len(idx.Files) != 0 {
		return errors.New("archive incomplete")
	}
	if op == "verify" {
		return nil
	}
	return os.Rename(tmp, dst)
}
func main() {
	if len(os.Args) < 3 || len(os.Args) > 4 {
		log.Fatal("reef-archive save STATE NEW_DIR | verify ARCHIVE | restore ARCHIVE NEW_STATE")
	}
	dst := ""
	if len(os.Args) == 4 {
		dst = os.Args[3]
	}
	if e := archive(os.Args[1], os.Args[2], dst); e != nil {
		log.Fatal(e)
	}
}

package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Both node roots must be siblings on one local filesystem. A single atomic
// directory rename commits ownership of disk, snapshot and restart policy.
// The destination keeps its CPUs paused until that rename is visible.
type transfer struct {
	Profile        compatibility
	PoolID         string
	From           string
	ID             string
	Marker         string
	Accel          string
	Kernel, Initrd string
}
type message struct {
	Stage string
	Error string
}

func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	return fmt.Sprintf("%x", sum.Sum(nil)), err
}
func (h *Host) fingerprints(d *domain, dir string) (string, string, error) {
	if !needsSource(d.Definition, dir) {
		return "private", "disk", nil
	}
	kernel, err := digest(filepath.Join(h.Images, d.Image))
	if err != nil {
		return "", "", err
	}
	if d.media() {
		return kernel, "disk", nil
	}
	initrd, err := digest(filepath.Join(h.Images, d.initrd()))
	return kernel, initrd, err
}
func (m *monitor) waitTransfer(ctx context.Context, timeout time.Duration) error {
	end := time.Now().Add(timeout)
	for time.Now().Before(end) {
		var reply struct {
			Status string
			Reason string `json:"error-desc"`
		}
		if err := m.run("query-migrate", nil, &reply); err != nil {
			return err
		}
		switch reply.Status {
		case "completed":
			return nil
		case "failed", "cancelled":
			return fmt.Errorf("migration %s: %s", reply.Status, reply.Reason)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errors.New("migration timed out")
}
func expect(dec *json.Decoder, stage string) error {
	var reply message
	if err := dec.Decode(&reply); err != nil {
		return fmt.Errorf("waiting for %s: %w", stage, err)
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	if reply.Stage != stage {
		return errors.New("unexpected migration stage")
	}
	return nil
}
func (h *Host) migrate(d *domain, target string) error {
	if h.Jail {
		return errors.New("use cold migration in jail mode")
	}
	if len(h.faults) > 0 || d.State != "running" || d.proc == nil || d.proc.qmp == nil || h.attached(d.ID) != "" {
		return errors.New("migration requires running x86 without a local volume")
	}
	peer, remote := strings.CutPrefix(target, "peer:")
	if remote {
		if h.remote == nil || h.remote.Peers[peer] == "" || !name.MatchString(peer) {
			return errors.New("unknown remote migration peer")
		}
		target = filepath.Join(filepath.Dir(h.Root), peer, "reef.sock")
	}
	dest := filepath.Dir(target)
	if !filepath.IsAbs(target) || filepath.Base(target) != "reef.sock" || dest == h.Root || filepath.Dir(dest) != filepath.Dir(h.Root) || !name.MatchString(filepath.Base(dest)) {
		return errors.New("require a different sibling node")
	}
	dir := h.path(d.ID, "")
	marker, err := os.CreateTemp(dir, ".move-")
	if err != nil {
		return err
	}
	marker.Close()
	defer os.Remove(marker.Name())
	kernel, initrd, err := h.fingerprints(d, dir)
	if err != nil {
		return err
	}
	profile, err := h.compatibility(d)
	if err != nil {
		return err
	}
	request := transfer{profile, h.PoolID, filepath.Base(h.Root), d.ID, filepath.Base(marker.Name()), d.Accelerator, kernel, initrd}
	payload, _ := json.Marshal(request)
	client := http.Client{Timeout: h.MigrationTimeout + 30*time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", target)
	}}}
	url := "http://reef/v1/incoming"
	if remote {
		cfg := h.remote.TLS.Clone()
		cfg.ServerName = peer
		client.Transport = &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true}
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		url = "https://" + h.remote.Peers[peer] + "/v1/incoming"
	}
	post, err := http.NewRequest("POST", url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	post.Header.Set("Content-Type", "application/json")
	if h.RequireEpoch {
		post.Header.Set(generationHeader, strconv.FormatUint(h.epoch, 10))
	}
	res, err := client.Do(post)
	if err != nil {
		return errors.New("destination unavailable")
	}
	defer res.Body.Close()
	dec := json.NewDecoder(io.LimitReader(res.Body, 8192))
	if err = expect(dec, "policy-ready"); err != nil {
		return err
	}
	monitor := d.proc.qmp
	uri := "unix:" + filepath.Join(dest, request.Marker)
	if remote {
		l, path, e := h.tunnel(peer, request.Marker)
		if e != nil {
			return e
		}
		defer l.Close()
		uri = "unix:" + path
	}
	if err = monitor.run("migrate", map[string]string{"uri": uri}, nil); err != nil {
		return err
	}
	if err = monitor.waitTransfer(context.Background(), h.MigrationTimeout); err != nil {
		_ = monitor.run("migrate_cancel", nil, nil)
		var state struct{ Running bool }
		if monitor.run("query-status", nil, &state) != nil || !state.Running {
			h.stop(d)
			d.State = "error"
			d.Error = err.Error()
		}
		return err
	}
	// The source is now in postmigrate. It must never be resumed as a second writer.
	if err = h.stop(d); err != nil {
		return err
	}
	if err = expect(dec, "paused"); err != nil {
		return err
	}
	final := filepath.Join(dest, d.ID)
	if _, err = os.Lstat(final); !os.IsNotExist(err) {
		return errors.New("destination directory already exists")
	}
	if err = os.Rename(dir, final); err != nil {
		return err
	}
	delete(h.machines, d.ID)
	os.Remove(filepath.Join(final, request.Marker))
	if err = expect(dec, "running"); err != nil {
		return fmt.Errorf("ownership moved, check destination: %w", err)
	}
	return nil
}

// Only trusted host agents use this private Unix endpoint. Stream progress to
// the sender while holding the lifecycle lock. Reject opposite moves promptly.
func (h *Host) receive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	send := func(msg message) error {
		if err := json.NewEncoder(w).Encode(msg); err != nil {
			return err
		}
		return http.NewResponseController(w).Flush()
	}
	var req transfer
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || !name.MatchString(req.From) || !name.MatchString(req.ID) || !strings.HasPrefix(req.Marker, ".move-") || !name.MatchString(strings.TrimPrefix(req.Marker, ".move-")) {
		send(message{Error: "invalid migration request"})
		return
	}
	if r.TLS != nil {
		if h.remote == nil || h.remote.Peers[req.From] == "" || len(r.TLS.VerifiedChains) == 0 || !slices.Contains(r.TLS.PeerCertificates[0].DNSNames, req.From) {
			send(message{Error: "migration source identity mismatch"})
			return
		}
		if _, busy := h.tunnels.LoadOrStore(req.Marker, req.From); busy {
			send(message{Error: "duplicate migration"})
			return
		}
		defer h.tunnels.Delete(req.Marker)
	}
	if !h.mu.TryLock() {
		send(message{Error: "destination busy"})
		return
	}
	defer h.mu.Unlock()
	if err := h.fence(r, false); err != nil {
		send(message{Error: err.Error()})
		return
	}
	if err := h.accept(r.Context(), req, send); err != nil {
		send(message{Error: err.Error()})
	}
}
func (h *Host) accept(ctx context.Context, req transfer, send func(message) error) error {
	if len(h.faults) > 0 || h.checkPool() != nil || req.PoolID != h.PoolID {
		return errors.New("incompatible storage pool")
	}
	from := filepath.Join(filepath.Dir(h.Root), req.From)
	src := filepath.Join(from, req.ID)
	dst := h.path(req.ID, "")
	if h.closing || h.machines[req.ID] != nil || from == h.Root {
		return errors.New("destination unavailable or duplicate ID")
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		return errors.New("duplicate destination")
	}
	info, err := os.Lstat(src)
	if err != nil || !info.IsDir() {
		return errors.New("source directory unavailable")
	}
	if st, err := os.Lstat(filepath.Join(src, req.Marker)); err != nil || !st.Mode().IsRegular() {
		return errors.New("missing source reservation")
	}
	b, err := os.ReadFile(filepath.Join(src, "domain.json"))
	var v View
	if err != nil || json.Unmarshal(b, &v) != nil || v.ID != req.ID || !v.x86() || validate(v.Definition) != nil {
		return errors.New("invalid incoming domain")
	}
	for _, existing := range h.machines {
		if existing.Project == v.Project && strings.EqualFold(existing.Name, v.Name) {
			return errors.New("duplicate domain name")
		}
	}
	d := &domain{View: v}
	if req.Profile.Isolation != h.isolation(d.Definition) {
		return errors.New("migration policy mismatch")
	}
	if err = h.bootMedia(v.Definition, src); err != nil {
		return err
	}
	kernel, initrd, err := h.fingerprints(d, src)
	if err != nil || kernel != req.Kernel || initrd != req.Initrd {
		return errors.New("image content differs")
	}
	disk := v.Disk
	_, err = os.Stat(filepath.Join(src, "checkpoint.raw"))
	d.Snapshot = err == nil
	if d.Snapshot {
		disk += v.Disk
	}
	if h.usage().UsedDisk+disk > h.Storage {
		return errors.New("insufficient target storage")
	}
	if err = h.boot(d, src, true); err != nil {
		return fmt.Errorf("incoming boot: %w", err)
	}
	defer func() {
		if h.machines[d.ID] != d && d.proc != nil {
			h.stop(d)
		}
	}()
	profile, e := h.compatibility(d)
	if e != nil || profile != req.Profile {
		return errors.New("QEMU version, firmware or virtual hardware differs")
	}
	if d.Accelerator != req.Accel {
		return errors.New("accelerator differs")
	}
	sock := filepath.Join(h.Root, req.Marker)
	defer os.Remove(sock)
	m := d.proc.qmp
	if err = m.run("migrate-incoming", map[string]string{"uri": "unix:" + sock}, nil); err != nil {
		return err
	}
	if err = send(message{Stage: "policy-ready"}); err != nil {
		return err
	}
	if err = m.waitTransfer(ctx, h.MigrationTimeout); err != nil {
		return err
	}
	var state struct{ Running bool }
	if err = m.run("query-status", nil, &state); err != nil {
		return err
	}
	if state.Running {
		return errors.New("expected a paused migration target")
	}
	if err = send(message{Stage: "paused"}); err != nil {
		return err
	}
	end := time.Now().Add(9 * time.Second)
	for time.Now().Before(end) {
		if moved, err := os.Lstat(dst); err == nil && os.SameFile(info, moved) {
			h.machines[d.ID] = d
			if err = m.forward(d.Ingress, true); err == nil {
				err = m.run("cont", nil, nil)
			}
			if err != nil {
				h.stop(d)
				h.retry(d, err)
				return err
			}
			return send(message{Stage: "running"})
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("source did not commit ownership")
}

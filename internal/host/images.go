package host

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
)

var initrdName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,80}\.initrd$`)

// Import trusted operator images only. Publish with link(2) so concurrent
// uploads never replace an existing image, even from another host agent.
func (h *Host) importImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	name := r.PathValue("name")
	if !imageName.MatchString(name) && !initrdName.MatchString(name) {
		http.Error(w, `{"error":"invalid image name"}`, 400)
		return
	}
	f, err := os.CreateTemp(h.Images, ".import-*")
	if err != nil {
		http.Error(w, `{"error":"image store is read-only"}`, 500)
		return
	}
	defer os.Remove(f.Name())
	limit := int64(64 << 20)
	if (Definition{Image: name}).media() {
		limit = 64 << 30
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), http.MaxBytesReader(w, r.Body, limit))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || n < 4 {
		http.Error(w, `{"error":"incomplete image or size outside accepted range"}`, 400)
		return
	}
	h.mu.Lock()
	if err = h.fence(r, true); err == nil {
		err = os.Link(f.Name(), filepath.Join(h.Images, name))
	}
	h.mu.Unlock()
	if err != nil {
		http.Error(w, `{"error":"cannot publish image, check name conflict or permissions"}`, 409)
		return
	}
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]any{"name": name, "bytes": n, "sha256": hex.EncodeToString(sum.Sum(nil))})
}

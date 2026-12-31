package host

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const generationHeader = "X-Shoal-Epoch"

func (h *Host) loadEpoch() error {
	if !h.RequireEpoch {
		return nil
	}
	b, e := os.ReadFile(filepath.Join(h.Root, ".epoch"))
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	h.epoch, e = strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return e
}

// Only the management controller can advance the term. A migration peer
// must match the term already accepted at the destination.
func (h *Host) fence(r *http.Request, advance bool) error {
	if !h.RequireEpoch {
		return nil
	}
	n, e := strconv.ParseUint(r.Header.Get(generationHeader), 10, 64)
	if e != nil || n == 0 || n < h.epoch || (!advance && n != h.epoch) {
		return errors.New("controller epoch missing or stale")
	}
	if n == h.epoch {
		return nil
	}
	if e = writeMetadata(h.Root, ".epoch", n); e != nil {
		return e
	}
	h.epoch = n
	dir, err := os.Open(h.Root)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
func (h *Host) permit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil && h.remote != nil {
			if len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
				http.Error(w, "missing identity", 403)
				return
			}
			for _, id := range r.TLS.PeerCertificates[0].DNSNames {
				if _, peer := h.remote.Peers[id]; peer && r.URL.Path != "/v1/incoming" && !strings.HasPrefix(r.URL.Path, "/v1/memory/") && r.URL.Path != "/v1/heartbeat" {
					http.Error(w, "migration peer only", 403)
					return
				}
				if slices.Contains(h.remote.Observers, id) && (r.Method != "GET" || r.URL.Path != "/v1/heartbeat" && r.URL.Path != "/v1/host") {
					http.Error(w, "observer only", 403)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

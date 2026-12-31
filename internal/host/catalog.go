package host

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type signedCatalog struct {
	Version int               `json:"version"`
	Images  map[string]string `json:"images"`
}

func (h *Host) loadCatalog() error {
	if h.Catalog == "" && h.CatalogKey == "" {
		return nil
	}
	key, e := os.ReadFile(h.CatalogKey)
	if e != nil {
		return e
	}
	block, _ := pem.Decode(key)
	if block == nil || block.Type != "PUBLIC KEY" {
		return errors.New("expected public key PEM")
	}
	pub, e := x509.ParsePKIXPublicKey(block.Bytes)
	signer, ok := pub.(ed25519.PublicKey)
	if e != nil || !ok {
		return errors.New("expected Ed25519 public key")
	}
	data, e := os.ReadFile(h.Catalog)
	if e != nil {
		return e
	}
	sig, e := os.ReadFile(h.Catalog + ".sig")
	if e != nil || !ed25519.Verify(signer, data, sig) {
		return errors.New("invalid image catalog signature")
	}
	var catalog signedCatalog
	if json.Unmarshal(data, &catalog) != nil || catalog.Version != 1 || len(catalog.Images) == 0 {
		return errors.New("invalid signed catalog")
	}
	for name, sum := range catalog.Images {
		raw, e := hex.DecodeString(sum)
		if !imageName.MatchString(name) && !initrdName.MatchString(name) || e != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != sum {
			return errors.New("invalid catalog entry")
		}
		if strings.HasSuffix(name, ".x86") && catalog.Images[(Definition{Image: name}).initrd()] == "" {
			return errors.New("missing signed initrd")
		}
	}
	h.trusted = catalog.Images
	hash := sha256.Sum256(data)
	h.catalogID = hex.EncodeToString(hash[:])
	return nil
}
func (h *Host) verifyCatalog(d Definition) error {
	if h.trusted == nil {
		return nil
	}
	files := []string{d.Image}
	if d.x86() && !d.media() {
		files = append(files, d.initrd())
	}
	for _, name := range files {
		pin := h.trusted[name]
		if pin == "" {
			return errors.New("image absent from trusted catalog")
		}
		sum, e := digest(filepath.Join(h.Images, name))
		if e != nil || sum != pin {
			return errors.New("image differs from signed catalog")
		}
	}
	if d.ImageDigest != "" && d.ImageDigest != h.trusted[d.Image] {
		return errors.New("template digest differs from catalog")
	}
	return nil
}

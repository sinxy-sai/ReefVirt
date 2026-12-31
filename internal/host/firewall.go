package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"
)

type filterRule struct {
	Direction, Protocol string
	Peer                netip.Prefix
	Port                uint16
}
type networkPolicy struct {
	Rules          []filterRule
	BytesPerSecond int64
}
type portGuard struct {
	lan     *lanSpec
	enforce bool
	policy  networkPolicy
	ip      netip.Addr
	mac     [6]byte
	mu      sync.Mutex
	window  time.Time
	used    [2]int64
}

func (h *Host) loadPolicy() error {
	if h.PolicyFile == "" {
		return nil
	}
	b, e := os.ReadFile(h.PolicyFile)
	if e != nil {
		return e
	}
	if e = json.Unmarshal(b, &h.filters); e != nil {
		return e
	}
	if len(h.filters) == 0 {
		return errors.New("empty port policy")
	}
	for seg, p := range h.filters {
		project, n, ok := strings.Cut(seg, "/")
		if !ok || !name.MatchString(project) || !name.MatchString(n) || p.BytesPerSecond < 0 || len(p.Rules) > 128 {
			return errors.New("invalid LAN policy")
		}
		for _, r := range p.Rules {
			if r.Direction != "in" && r.Direction != "out" || r.Protocol != "tcp" && r.Protocol != "udp" && r.Protocol != "icmp" || !r.Peer.IsValid() || !r.Peer.Addr().Is4() || r.Protocol == "icmp" && r.Port != 0 {
				return errors.New("invalid LAN filter")
			}
		}
	}
	return nil
}
func (h *Host) guard(d Definition) (*portGuard, error) {
	if d.LAN != nil && (!h.LocalDHCP || !d.LAN.valid(d.FixedIP)) {
		return nil, errors.New("invalid local lease")
	}
	if h.filters == nil && d.LAN == nil {
		return nil, nil
	}
	p, ok := h.filters[d.Project+"/"+d.Network]
	ip, e := netip.ParseAddr(d.FixedIP)
	if !d.x86() || !ok && h.filters != nil || e != nil || !ip.Is4() || !ip.IsPrivate() {
		return nil, errors.New("port policy requires an enrolled IPv4 subnet and x86 guest")
	}
	sum := sha256.Sum256([]byte(d.Project + "/" + d.ID))
	return &portGuard{lan: d.LAN, enforce: h.filters != nil, ip: ip, policy: p, mac: [6]byte{0x52, 0x54, 0, sum[0], sum[1], sum[2]}}, nil
}
func (g *portGuard) allow(b []byte, out bool) bool {
	if g == nil || !g.enforce {
		return true
	}
	if len(b) < 14 || out && !bytes.Equal(b[6:12], g.mac[:]) {
		return false
	}
	if g.policy.BytesPerSecond > 0 {
		g.mu.Lock()
		defer g.mu.Unlock()
		if time.Since(g.window) >= time.Second {
			g.window = time.Now()
			g.used = [2]int64{}
		}
		idx := 0
		if out {
			idx = 1
		}
		if g.used[idx]+int64(len(b)) > g.policy.BytesPerSecond {
			return false
		}
		g.used[idx] += int64(len(b))
	}
	u := binary.BigEndian.Uint16
	typ := u(b[12:])
	b = b[14:]
	if typ == 0x806 {
		if len(b) < 28 || u(b) != 1 || u(b[2:]) != 0x800 || b[4] != 6 || b[5] != 4 || u(b[6:]) < 1 || u(b[6:]) > 2 {
			return false
		}
		if out {
			return bytes.Equal(b[8:14], g.mac[:]) && (bytes.Equal(b[14:18], g.ip.AsSlice()) || u(b[6:]) == 1 && u(b[14:]) == 0 && u(b[16:]) == 0)
		}
		return bytes.Equal(b[24:28], g.ip.AsSlice())
	}
	if typ != 0x800 || len(b) < 20 || b[0] != 0x45 || u(b[6:])&0x3fff != 0 || int(u(b[2:])) > len(b) || u(b[2:]) < 20 {
		return false
	}
	b = b[:u(b[2:])]
	src := netip.AddrFrom4([4]byte(b[12:16]))
	dst := netip.AddrFrom4([4]byte(b[16:20]))
	proto, port := "icmp", uint16(0)
	switch b[9] {
	case 6, 17:
		if len(b) < 28 {
			return false
		}
		proto = "tcp"
		port = u(b[22:])
		if b[9] == 17 {
			proto = "udp"
			if out && u(b[20:]) == 68 && port == 67 && (src.IsUnspecified() || src == g.ip) {
				return true
			}
			if !out && u(b[20:]) == 67 && port == 68 && (dst == g.ip || dst == netip.AddrFrom4([4]byte{255, 255, 255, 255})) {
				return true
			}
			if out && u(b[20:]) == 67 {
				return false
			}
		} else if len(b) < 40 {
			return false
		}
	case 1:
		if len(b) < 28 {
			return false
		}
	default:
		return false
	}
	local, peer, dir := dst, src, "in"
	if out {
		local, peer, dir = src, dst, "out"
	}
	if local != g.ip {
		return false
	}
	for _, r := range g.policy.Rules {
		if r.Direction == dir && r.Protocol == proto && (r.Port == 0 || r.Port == port) && r.Peer.Contains(peer) {
			return true
		}
	}
	return false
}

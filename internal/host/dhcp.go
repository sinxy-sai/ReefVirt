// Adapted from ShoalStack subnets.go, MIT, Copyright (c) 2026 sinxy-sai.
package host

import (
	"encoding/binary"
	"net"
	"net/netip"
)

type lanSpec struct{ CIDR, Gateway, DNS string }

func (n lanSpec) valid(fixed string) bool {
	p, e := netip.ParsePrefix(n.CIDR)
	ip, x := netip.ParseAddr(fixed)
	if e != nil || x != nil || !ip.Is4() || !p.Addr().IsPrivate() || p.Bits() < 16 || p.Bits() > 29 || p != p.Masked() || !p.Contains(ip) || !p.Contains(ip.Next()) || !p.Addr().Next().Less(ip) {
		return false
	}
	if n.Gateway != "" && n.Gateway != p.Addr().Next().String() {
		return false
	}
	if n.DNS != "" {
		d, e := netip.ParseAddr(n.DNS)
		return e == nil && d.Is4() && d.IsGlobalUnicast()
	}
	return true
}
func (g *portGuard) dhcp(in []byte) []byte {
	if g == nil || g.lan == nil {
		return nil
	}
	b := binary.BigEndian
	if len(in) < 282 || b.Uint16(in[12:]) != 0x800 || in[14] != 0x45 || in[23] != 17 || b.Uint16(in[34:]) != 68 || b.Uint16(in[36:]) != 67 {
		return nil
	}
	req := in[42:]
	if req[0] != 1 || req[1] != 1 || req[2] != 6 || b.Uint32(req[236:]) != 0x63825363 || string(in[6:12]) != string(req[28:34]) {
		return nil
	}
	var kind byte
	var requested, server []byte
	for opts := req[240:]; len(opts) > 0; {
		if opts[0] == 255 {
			break
		}
		if opts[0] == 0 {
			opts = opts[1:]
			continue
		}
		if len(opts) < 2 || int(opts[1])+2 > len(opts) {
			return nil
		}
		data := opts[2 : 2+int(opts[1])]
		switch opts[0] {
		case 53:
			if len(data) == 1 {
				kind = data[0]
			}
		case 50:
			requested = data
		case 54:
			server = data
		}
		opts = opts[2+len(data):]
	}
	if kind != 1 && kind != 3 {
		return nil
	}
	if string(in[6:12]) != string(g.mac[:]) {
		return nil
	}
	n := g.lan
	p := netip.MustParsePrefix(n.CIDR)
	ip := g.ip.AsSlice()
	gw := p.Addr().Next().AsSlice()
	if len(server) > 0 && string(server) != string(gw) || len(requested) > 0 && kind == 3 && string(requested) != string(ip) {
		return nil
	}
	reply := make([]byte, 342)
	copy(reply[:6], []byte{255, 255, 255, 255, 255, 255})
	copy(reply[6:], []byte{2, 0, 0, 0, 0, 1, 8, 0})
	hdr := reply[14:34]
	hdr[0] = 0x45
	b.PutUint16(hdr[2:], 328)
	hdr[8] = 64
	hdr[9] = 17
	copy(hdr[12:], gw)
	copy(hdr[16:], reply[:4])
	var sum uint32
	for i := 0; i < 20; i += 2 {
		sum += uint32(b.Uint16(hdr[i:]))
	}
	for sum > 65535 {
		sum = (sum & 65535) + (sum >> 16)
	}
	b.PutUint16(hdr[10:], ^uint16(sum))
	copy(reply[34:], []byte{0, 67, 0, 68, 1, 52})
	out := reply[42:]
	copy(out, req[:44])
	out[0] = 2
	clear(out[12:28])
	copy(out[16:], ip)
	copy(out[20:], gw)
	msg := byte(2)
	if kind == 3 {
		msg = 5
	}
	opts := []byte{99, 130, 83, 99, 53, 1, msg, 54, 4}
	opts = append(opts, gw...)
	opts = append(opts, 51, 4, 0, 0, 14, 16, 1, 4)
	opts = append(opts, net.CIDRMask(p.Bits(), 32)...)
	if n.Gateway != "" {
		opts = append(opts, 3, 4)
		opts = append(opts, gw...)
	}
	if n.DNS != "" {
		opts = append(opts, 6, 4)
		opts = append(opts, netip.MustParseAddr(n.DNS).AsSlice()...)
	}
	copy(out[236:], append(opts, 255))
	return reply
}

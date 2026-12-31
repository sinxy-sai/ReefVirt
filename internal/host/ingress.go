package host

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

type Rule struct {
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	Guest    int    `json:"guestPort"`
}
type Ingress struct {
	IP    string `json:"ip"`
	Group string `json:"group"`
	Rules []Rule `json:"rules"`
}

func (i *Ingress) valid() bool {
	addr, err := netip.ParseAddr(i.IP)
	if err != nil || !addr.Is4() || !(addr.IsLoopback() || addr.IsGlobalUnicast()) || !name.MatchString(i.Group) || len(i.Rules) > 16 {
		return false
	}
	used := map[Rule]bool{}
	for _, r := range i.Rules {
		if (r.Protocol != "tcp" && r.Protocol != "udp") || r.Port < 1024 || r.Port > 65535 || r.Guest < 1 || r.Guest > 65535 {
			return false
		}
		r.Guest = 0
		if used[r] {
			return false
		}
		used[r] = true
	}
	return true
}

// A known refusal can be rolled back without interrupting the guest.
type forwardRefused struct{ error }

// QEMU exposes slirp forwarding through HMP over the private QMP stream.
// Interpolate only canonical IPv4, validated protocol names and integers.
func (m *monitor) forward(i *Ingress, add bool) error {
	if i == nil {
		return nil
	}
	if !i.valid() {
		return errors.New("invalid forwarding policy")
	}
	for index, r := range i.Rules {
		addr := fmt.Sprintf("%s:%s:%d", r.Protocol, i.IP, r.Port)
		line := "hostfwd_remove wan " + addr
		if add {
			line = fmt.Sprintf("hostfwd_add wan %s-10.0.2.15:%d", addr, r.Guest)
		}
		var reply string
		if err := m.run("human-monitor-command", map[string]string{"command-line": line}, &reply); err != nil {
			return err
		}
		reply = strings.TrimSpace(reply)
		if add && reply != "" {
			subset := *i
			subset.Rules = i.Rules[:index]
			err := fmt.Errorf("QEMU refused %s: %s", addr, reply)
			if rollback := m.forward(&subset, false); rollback != nil {
				return errors.Join(err, rollback)
			}
			return forwardRefused{err}
		}
		if !add && !strings.HasSuffix(reply, " removed") {
			return fmt.Errorf("QEMU forwarding failed on %s: %s", addr, reply)
		}
	}
	return nil
}

func (h *Host) updateIngress(d *domain, next *Ingress) error {
	if h.Jail && next != nil {
		return errors.New("jail forbids host forwarding")
	}
	if !d.x86() || next != nil && !next.valid() || (d.Ingress == nil) == (next == nil) {
		return errors.New("require x86 and exactly one association change")
	}
	if next != nil {
		for _, other := range h.machines {
			if other.Ingress != nil && other.Ingress.IP == next.IP {
				return errors.New("address in use")
			}
		}
	}
	// Graceful removal can't be assumed after an unexpected monitor reply.
	// On any partial change, end the process so no unaudited listener survives.
	fail := func(err error) error {
		if d.proc != nil {
			if stopErr := h.stop(d); stopErr != nil {
				return errors.Join(err, stopErr)
			}
			d.State = "error"
			d.Error = err.Error()
			h.retry(d, err)
		}
		return err
	}
	if d.proc != nil {
		policy := next
		if next == nil {
			policy = d.Ingress
		}
		if err := d.proc.qmp.forward(policy, next != nil); err != nil {
			var refused forwardRefused
			if errors.As(err, &refused) {
				return err
			}
			return fail(err)
		}
	}
	v := d.View
	v.Ingress = next
	if err := writeMetadata(h.path(d.ID, ""), "domain.json", v); err != nil {
		return fail(err)
	}
	d.View = v
	return nil
}

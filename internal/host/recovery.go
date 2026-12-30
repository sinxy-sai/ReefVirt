package host

import "time"

// Persist operator intent separately from transient process state. An orderly
// stop clears intent. Closing the agent preserves it for the next owner.
func (h *Host) policy(d *domain, enabled, desired bool) error {
	v := d.View
	v.AutoRecover = enabled
	v.Desired = desired
	if err := writeMetadata(h.path(d.ID, ""), "domain.json", v); err != nil {
		return err
	}
	d.View = v
	d.failures = 0
	return nil
}
func (h *Host) retry(d *domain, reason error) {
	if h.closing || h.machines[d.ID] != d || !d.AutoRecover || !d.Desired {
		return
	}
	d.State = "error"
	d.Error = reason.Error()
	if d.failures >= 4 {
		d.Error += " (recovery retries exhausted)"
		return
	}
	d.failures++
	attempt := d.failures
	time.AfterFunc(time.Second<<(attempt-1), func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.closing || h.machines[d.ID] != d || d.proc != nil || !d.Desired || attempt != d.failures {
			return
		}
		if err := h.start(d); err != nil {
			h.retry(d, err)
		}
	})
}

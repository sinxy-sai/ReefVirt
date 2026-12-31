package host

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"
)

// Expose a small, read-only subset. Never relay arbitrary guest-exec requests.
func (h *Host) guest(d *domain, op string) (any, int, error) {
	if d.proc == nil || d.proc.qmp == nil || d.State != "running" {
		return nil, 409, errors.New("requires a running x86 guest")
	}
	if op == "shutdown" {
		if err := d.proc.qmp.run("system_powerdown", nil, nil); err != nil {
			return nil, 409, err
		}
		return map[string]bool{"requested": true}, 202, nil
	}
	if !h.GuestServices {
		return nil, 409, errors.New("guest services disabled")
	}
	if op == "display" {
		path := h.path(d.ID, "display.sock")
		st, err := os.Stat(path)
		if err != nil || st.Mode()&os.ModeSocket == 0 {
			return nil, 409, errors.New("VNC unavailable")
		}
		return map[string]string{"unix": path}, 200, nil
	}
	command := map[string]string{"guest-ping": "guest-ping", "guest-network": "guest-network-get-interfaces", "guest-os": "guest-get-osinfo"}[op]
	if command == "" {
		return nil, 400, errors.New("unsupported operation")
	}
	c, err := net.DialTimeout("unix", h.path(d.ID, "qga.sock"), time.Second)
	if err != nil {
		return nil, 409, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	id := time.Now().UnixNano()
	if err = json.NewEncoder(c).Encode(map[string]any{"execute": command, "id": id}); err != nil {
		return nil, 409, err
	}
	dec := json.NewDecoder(io.LimitReader(c, 1<<20))
	for {
		var msg struct {
			ID     int64
			Result json.RawMessage `json:"return"`
		}
		if err = dec.Decode(&msg); err != nil {
			return nil, 504, errors.New("guest agent unavailable")
		}
		if msg.ID != id {
			continue
		}
		if msg.Result == nil {
			return nil, 409, errors.New("guest rejected query")
		}
		return msg.Result, 200, nil
	}
}

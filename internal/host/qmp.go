package host

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// The lifecycle mutex guarantees at most one outstanding command. Async
// events may be interleaved with replies, including between two commands.
type monitor struct {
	conn    net.Conn
	decoder *json.Decoder
}

func openMonitor(conn net.Conn) (*monitor, string, error) {
	m := &monitor{conn, json.NewDecoder(conn)}
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	var hello struct{ QMP json.RawMessage }
	if err := m.decoder.Decode(&hello); err != nil {
		return nil, "", err
	}
	if hello.QMP == nil {
		return nil, "", errors.New("missing QMP greeting")
	}
	if err := m.run("qmp_capabilities", nil, nil); err != nil {
		return nil, "", err
	}
	var accel struct{ Enabled bool }
	if err := m.run("query-kvm", nil, &accel); err != nil {
		return nil, "", err
	}
	if accel.Enabled {
		return m, "kvm", nil
	}
	return m, "tcg", nil
}
func (m *monitor) run(command string, args any, out any) error {
	if err := m.conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	req := map[string]any{"execute": command}
	if args != nil {
		req["arguments"] = args
	}
	if err := json.NewEncoder(m.conn).Encode(req); err != nil {
		return err
	}
	for {
		var msg struct {
			Event  string
			Error  *struct{ Desc string }
			Result json.RawMessage `json:"return"`
		}
		if err := m.decoder.Decode(&msg); err != nil {
			return err
		}
		if msg.Event != "" {
			continue
		}
		if msg.Error != nil {
			return errors.New(msg.Error.Desc)
		}
		if msg.Result == nil {
			return errors.New("invalid QMP response")
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(msg.Result, out)
	}
}

// QEMU socket netdev uses one big-endian length followed by one Ethernet frame.
type framedConn struct {
	net.Conn
	mu sync.Mutex
}

func (c *framedConn) Read(buf []byte) (int, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(c.Conn, prefix[:]); err != nil {
		return 0, err
	}
	n := binary.BigEndian.Uint32(prefix[:])
	if n == 0 || n > uint32(len(buf)) {
		return 0, errors.New("invalid network frame size")
	}
	return io.ReadFull(c.Conn, buf[:n])
}
func (c *framedConn) Write(pkt []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	buf := binary.BigEndian.AppendUint32(nil, uint32(len(pkt)))
	n, err := c.Conn.Write(append(buf, pkt...))
	if n > 0 && n != len(pkt)+4 {
		c.Close()
		return 0, io.ErrShortWrite
	}
	if err != nil {
		return 0, err
	}
	return len(pkt), nil
}

package host

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentRPC(t *testing.T) {
	c := config(t)
	c.GuestServices = true
	h := serve(t, c)
	dir := h.path("vm", "")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	l, e := net.Listen("unix", filepath.Join(dir, "qga.sock"))
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	go func() {
		c, e := l.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		var q struct {
			ID      int64
			Execute string
		}
		if json.NewDecoder(c).Decode(&q) != nil || q.Execute != "guest-get-osinfo" {
			return
		}
		json.NewEncoder(c).Encode(map[string]any{"id": q.ID, "return": "Linux"})
	}()
	d := &domain{View: View{Definition: Definition{ID: "vm"}, State: "running"}, proc: &process{qmp: &monitor{}}}
	if _, code, _ := h.guest(d, "guest-exec"); code != 400 {
		t.Fatal("unrestricted commands")
	}
	if v, code, e := h.guest(d, "guest-os"); code != 200 || string(v.(json.RawMessage)) != "\"Linux\"" {
		t.Fatal(v, code, e)
	}
}

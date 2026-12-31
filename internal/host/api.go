package host

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

func (h *Host) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /v1/maintenance/{mode}", h.handle)
	m.HandleFunc("POST /v1/reservations/{reservation}/cancel", h.handle)
	m.HandleFunc("POST /v1/memory/{marker}", h.memory)
	m.HandleFunc("GET /v1/heartbeat", h.heartbeat)
	m.HandleFunc("GET /v1/images/{name}", h.exportImage)
	m.HandleFunc("PUT /v1/images/{name}", h.importImage)
	m.HandleFunc("POST /v1/incoming", h.receive)
	for _, pattern := range []string{"POST /v1/volumes", "POST /v1/volumes/{id}/{action}", "DELETE /v1/volumes/{id}", "GET /v1/host", "POST /v1/domains", "GET /v1/domains/{id}", "DELETE /v1/domains/{id}", "GET /v1/domains/{id}/console", "POST /v1/domains/{id}/{action}"} {
		m.HandleFunc(pattern, h.handle)
	}
	return h.permit(m)
}

func (h *Host) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if err != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	h.mu.Lock()
	resp, status, err := h.route(r, b)
	h.mu.Unlock()
	if err != nil {
		resp = map[string]string{"error": err.Error()}
	}
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(resp)
}

func (h *Host) route(r *http.Request, b []byte) (any, int, error) {
	if err := h.checkPool(); err != nil {
		return nil, 503, err
	}
	h.trackMoves()
	if h.closing {
		return nil, 503, errors.New("host is stopping")
	}
	if r.Method != "GET" && r.Method != "HEAD" || r.URL.Path == "/v1/host" && r.Header.Get(generationHeader) != "" {
		if e := h.fence(r, true); e != nil {
			return nil, 409, e
		}
	}
	if mode := r.PathValue("mode"); mode != "" {
		return h.maintain(mode)
	}
	if id := r.PathValue("reservation"); id != "" {
		return h.cancelReservation(id)
	}
	if strings.HasPrefix(r.URL.Path, "/v1/volumes") {
		return h.volumeRoute(r, b)
	}
	id, op := r.PathValue("id"), r.PathValue("action")
	if id == "" {
		if r.Method == "GET" || r.Method == "HEAD" {
			return h.report(), 200, nil
		}
		var spec Definition
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if dec.Decode(&spec) != nil || dec.Decode(&struct{}{}) != io.EOF {
			return nil, 400, errors.New("invalid domain definition")
		}
		d, err := h.define(spec)
		if err != nil {
			return nil, 409, err
		}
		return d.view(), 201, nil
	}
	d := h.machines[id]
	if d == nil {
		return nil, 404, errors.New("unknown domain")
	}
	switch r.Method {
	case "GET", "HEAD":
		if r.Pattern == "GET /v1/domains/{id}/console" {
			return map[string]string{"text": d.log.String()}, 200, nil
		}
	case "DELETE":
		if err := h.remove(d); err != nil {
			return nil, 409, err
		}
		return struct{}{}, 200, nil
	case "POST":
		if op == "shutdown" || op == "display" || strings.HasPrefix(op, "guest-") {
			return h.guest(d, op)
		}
		if op == "ingress" {
			var request struct {
				Ingress *Ingress `json:"ingress"`
			}
			if json.Unmarshal(b, &request) != nil {
				return nil, 400, errors.New("invalid ingress")
			}
			if err := h.updateIngress(d, request.Ingress); err != nil {
				return nil, 409, err
			}
			return d.view(), 200, nil
		}
		if op == "migrate" {
			var req struct{ Target string }
			if json.Unmarshal(b, &req) != nil {
				return nil, 400, errors.New("missing target")
			}
			if err := h.migrate(d, req.Target); err != nil {
				return nil, 409, err
			}
			return map[string]string{"id": id, "state": "running"}, 200, nil
		}
		if op == "console" {
			var v struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(b, &v) != nil || len(v.Text) == 0 || len(v.Text) > 1024 {
				return nil, 400, errors.New("invalid console input")
			}
			if d.State != "running" {
				return nil, 409, errors.New("domain is not running")
			}
			select {
			case d.proc.input <- v.Text:
			default:
				return nil, 429, errors.New("serial input queue full")
			}
		} else if err := h.action(d, op); err != nil {
			return nil, 409, err
		}
	}
	return d.view(), 200, nil
}

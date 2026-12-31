// reefctl is a small client for the private host socket.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"time"
)

func main() {
	log.SetFlags(0)
	epoch := flag.String("epoch", "", "current controller revision for writes")
	sock := flag.String("socket", "state/reef.sock", "ReefVirt socket")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, `reefctl [-socket PATH] list | drain | activate | define FILE.json | COMMAND ID [TEXT]
COMMAND: shutdown display guest-ping guest-os guest-network eject show start pause resume restart stop snapshot restore discard-snapshot console send delete`)
	}
	flag.Parse()
	op, id := flag.Arg(0), flag.Arg(1)
	method, path := "GET", "/v1/domains/"+id
	var body []byte
	if op != "drain" && op != "activate" && op != "list" && op != "define" && !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(id) {
		flag.Usage()
		os.Exit(2)
	}
	switch op {
	case "drain", "activate":
		method = "POST"
		path = "/v1/maintenance/" + op
	case "list":
		path = "/v1/host"
	case "define":
		method = "POST"
		path = "/v1/domains"
		b, err := os.ReadFile(id)
		if err != nil {
			log.Fatal(err)
		}
		body = b
	case "show":
	case "delete":
		method = "DELETE"
	case "console":
		path += "/console"
	case "send":
		method = "POST"
		path += "/console"
		body, _ = json.Marshal(map[string]string{"text": flag.Arg(2) + "\r"})
	case "shutdown", "guest-ping", "guest-network", "guest-os", "display", "eject", "start", "pause", "resume", "restart", "stop", "backup", "snapshot", "restore", "discard-snapshot":
		method = "POST"
		path += "/" + op
	default:
		flag.Usage()
		os.Exit(2)
	}
	client := http.Client{Timeout: time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", *sock)
		},
	}}
	req, err := http.NewRequest(method, "http://reef"+path, bytes.NewReader(body))
	if err != nil {
		log.Fatal(err)
	}
	if *epoch != "" {
		req.Header.Set("X-Shoal-Epoch", *epoch)
	}
	r, err := client.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	defer r.Body.Close()
	out, err := io.ReadAll(r.Body)
	if err != nil {
		log.Fatal(err)
	}
	if r.StatusCode >= 300 {
		log.Fatalf("%s: %s", r.Status, out)
	}
	if op == "console" {
		var tail struct{ Text string }
		if err = json.Unmarshal(out, &tail); err != nil {
			log.Fatal(err)
		}
		fmt.Print(tail.Text)
	} else {
		var pretty bytes.Buffer
		if err = json.Indent(&pretty, out, "", "  "); err != nil {
			log.Fatal(err)
		}
		fmt.Print(pretty.String())
	}
}

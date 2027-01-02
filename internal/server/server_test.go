package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"kirilldesk/internal/config"
	"kirilldesk/internal/events"
	"kirilldesk/internal/qr"
	"kirilldesk/internal/storage"
)

func TestQRFormatAndSVG(t *testing.T) {
	if got := qr.FormatBits(0); got != 0x77C4 {
		t.Fatalf("FormatBits(0) = %#x, want 0x77c4", got)
	}
	if got := qr.FormatBits(1); got != 0x72F3 {
		t.Fatalf("FormatBits(1) = %#x, want 0x72f3", got)
	}
	u := "http://192.168.1.9:8787/?t=K7P9M2"
	m, err := qr.MakeMatrix(u)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 29 || len(m[0]) != 29 {
		t.Fatalf("unexpected QR size %dx%d", len(m), len(m[0]))
	}
	svg, err := qr.RenderSVG(u, 3)
	if err != nil || !strings.Contains(svg, "<svg") {
		t.Fatalf("invalid SVG: %v", err)
	}
}

func TestSanitizeAndUA(t *testing.T) {
	if got := storage.SanitizeFilename("../../evil:name?.jpg"); got != "evil_name_.jpg" {
		t.Fatalf("got %q", got)
	}
	if got := storage.SanitizeFilename("CON.txt"); got != "_CON.txt" {
		t.Fatalf("got %q", got)
	}
	dev, br := ParseUserAgent("Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Safari/604.1", false)
	if dev != "iPhone" || br != "Safari" {
		t.Fatalf("got %q / %q", dev, br)
	}
}

func TestEventBusDedupAndKick(t *testing.T) {
	bus := events.NewBus()
	c1 := bus.Subscribe("cid1", "127.0.0.1", "Этот ПК", "Edge", true)
	c2 := bus.Subscribe("cid1", "127.0.0.1", "Этот ПК", "Edge", true)
	if bus.Count() != 1 {
		t.Fatalf("expected count 1 on refresh, got %d", bus.Count())
	}
	if bus.Unsubscribe(c1) {
		t.Fatalf("stale connection must not remove newer one")
	}
	phone := bus.Subscribe("ph1", "192.168.1.40", "iPhone", "Safari", false)
	if bus.Count() != 2 {
		t.Fatalf("expected count 2, got %d", bus.Count())
	}
	kicked := bus.KickRemoteClients()
	if kicked != 1 || bus.Count() != 1 {
		t.Fatalf("expected 1 kicked & 1 left, got %d / %d", kicked, bus.Count())
	}
	msg := <-phone.Ch
	if !strings.Contains(msg, "kicked") {
		t.Fatalf("expected kicked event, got %q", msg)
	}
	_ = bus.Unsubscribe(c2)
}

func TestServerIntegration(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default(tmp)
	cfg.Host = "127.0.0.1"
	cfg.Port = 0
	cfg.Token = "TEST42"
	cfgPath := filepath.Join(tmp, "config.json")

	srv := New(cfg, cfgPath, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.RequestShutdown()

	base := "http://" + ln.Addr().String()

	// Status & QR
	resp, err := http.Get(base + "/api/status")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("status failed: %v", err)
	}
	var st map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&st)
	resp.Body.Close()
	if st["token"] != "TEST42" {
		t.Fatalf("unexpected token: %v", st["token"])
	}

	// Upload + Range download + Delete
	payload := bytes.Repeat([]byte("0123456789ABCDEF"), 4096)
	fname := "Тестовый файл.bin"
	req, _ := http.NewRequest("POST", base+"/api/files/upload", bytes.NewReader(payload))
	req.Header.Set("X-Filename", url.PathEscape(fname))
	req.Header.Set("X-Device", url.PathEscape("iPhone"))
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 201 {
		t.Fatalf("upload failed: %v", err)
	}
	resp.Body.Close()

	// Range 206
	req, _ = http.NewRequest("GET", base+"/api/files/"+url.PathEscape(fname), nil)
	req.Header.Set("Range", "bytes=10-19")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 206 {
		t.Fatalf("range failed: %v status=%v", err, resp)
	}
	part, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Equal(part, payload[10:20]) {
		t.Fatalf("range bytes mismatch")
	}

	// Delete
	req, _ = http.NewRequest("DELETE", base+"/api/files/"+url.PathEscape(fname), nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("delete failed: %v", err)
	}
	resp.Body.Close()

	// Notes + Module disk_info
	resp, err = http.Post(base+"/api/notes", "application/json", strings.NewReader(`{"text":"привет https://example.com","sender":"Android"}`))
	if err != nil || resp.StatusCode != 201 {
		t.Fatalf("note create failed: %v", err)
	}
	resp.Body.Close()

	resp, err = http.Post(base+"/api/modules/pc_tools/disk_info", "application/json", strings.NewReader(`{}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("disk_info failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "Свободно") {
		t.Fatalf("unexpected disk_info: %s", string(body))
	}
}

package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"kirilldesk/internal/config"
	"kirilldesk/internal/events"
	"kirilldesk/internal/modules"
	"kirilldesk/internal/qr"
	"kirilldesk/internal/storage"
	"kirilldesk/internal/syswin"
	webassets "kirilldesk/web"
)

const iconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="16" fill="#4f46e5"/><path d="M22 36l10-12 10 12M32 24v22" stroke="#fff" stroke-width="4.5" stroke-linecap="round" stroke-linejoin="round" fill="none"/><path d="M18 48h28" stroke="#a5b4fc" stroke-width="4" stroke-linecap="round"/></svg>`

func extractAndroidModel(ua string) string {
	low := strings.ToLower(ua)
	idx := strings.Index(low, "android ")
	if idx < 0 {
		return ""
	}
	rest := ua[idx+8:]
	semi := strings.IndexByte(rest, ';')
	if semi < 0 {
		return ""
	}
	rest = strings.TrimSpace(rest[semi+1:])
	end := strings.IndexAny(rest, ";)")
	if end >= 0 {
		rest = rest[:end]
	}
	if bIdx := strings.Index(rest, " Build/"); bIdx >= 0 {
		rest = rest[:bIdx]
	}
	return strings.TrimSpace(rest)
}

func ParseUserAgent(ua string, isLocalhost bool) (device, browser string) {
	switch {
	case strings.Contains(ua, "YaBrowser"):
		browser = "Яндекс.Браузер"
	case strings.Contains(ua, "Edg/") || strings.Contains(ua, "EdgA/") || strings.Contains(ua, "EdgiOS/"):
		browser = "Edge"
	case strings.Contains(ua, "OPR/") || strings.Contains(ua, "Opera"):
		browser = "Opera"
	case strings.Contains(ua, "Firefox/") || strings.Contains(ua, "FxiOS/"):
		browser = "Firefox"
	case strings.Contains(ua, "Chrome/") || strings.Contains(ua, "CriOS/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	default:
		browser = "Браузер"
	}

	if isLocalhost {
		return "Этот ПК", browser
	}
	if strings.Contains(ua, "iPhone") {
		return "iPhone", browser
	}
	if strings.Contains(ua, "iPad") {
		return "iPad", browser
	}
	if model := extractAndroidModel(ua); model != "" {
		if strings.ToUpper(model) != "K" {
			runes := []rune(model)
			if len(runes) > 28 {
				model = string(runes[:28])
			}
			return "Android (" + model + ")", browser
		}
		return "Android", browser
	}
	if strings.Contains(ua, "Android") {
		return "Android", browser
	}
	if strings.Contains(ua, "Windows") {
		return "ПК (Windows)", browser
	}
	if strings.Contains(ua, "Macintosh") {
		return "Mac", browser
	}
	if strings.Contains(ua, "Linux") {
		return "Linux", browser
	}
	return "Устройство", browser
}

type Server struct {
	Config     *config.Config
	ConfigPath string
	Store      *storage.Store
	Events     *events.Bus
	Modules    *modules.Registry
	Port       int

	cfgMu        sync.RWMutex
	httpServer   *http.Server
	shutdownCh   chan struct{}
	shutdownOnce sync.Once
}

func New(cfg *config.Config, cfgPath, exePath string) *Server {
	s := &Server{
		Config:     cfg,
		ConfigPath: cfgPath,
		Store:      storage.New(cfg.ResolvedInbox(), cfg.ResolvedData(), cfg.MaxNotes),
		Events:     events.NewBus(),
		Modules:    modules.NewRegistry(),
		Port:       cfg.Port,
		shutdownCh: make(chan struct{}),
	}
	modules.RegisterBuiltins(s.Modules, cfg.ResolvedInbox(), exePath, cfg.BaseDir, s.RequestShutdown)
	s.httpServer = &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 15 * time.Second,
	}
	return s
}

func (s *Server) ListenAndServe() error {
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", s.Config.Host, s.Config.Port))
	if err != nil {
		return err
	}
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.Port = tcpAddr.Port
	}
	err = s.httpServer.Serve(ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (s *Server) Serve(ln net.Listener) error {
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		s.Port = tcpAddr.Port
	}
	err := s.httpServer.Serve(ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (s *Server) RequestShutdown() {
	s.shutdownOnce.Do(func() {
		s.Events.Publish("host_stopped", map[string]string{"reason": "Хост остановлен с ПК"})
		close(s.shutdownCh)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.httpServer.Shutdown(ctx)
	})
}

func (s *Server) BuildPairURL(ip string) string {
	if ip == "" {
		ip = config.GetLANIPs()[0]
	}
	s.cfgMu.RLock()
	auth := s.Config.AuthEnabled
	token := s.Config.Token
	s.cfgMu.RUnlock()

	base := fmt.Sprintf("http://%s:%d/", ip, s.Port)
	if auth && token != "" {
		return base + "?t=" + url.QueryEscape(token)
	}
	return base
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isLocalhost(r *http.Request) bool {
	ip := clientIP(r)
	return ip == "127.0.0.1" || ip == "::1" || ip == "::ffff:127.0.0.1"
}

func (s *Server) tokenMatches(candidate string) bool {
	s.cfgMu.RLock()
	expected := strings.ToUpper(strings.TrimSpace(s.Config.Token))
	s.cfgMu.RUnlock()

	cand := strings.ToUpper(strings.TrimSpace(candidate))
	if expected == "" || cand == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cand), []byte(expected)) == 1
}

func (s *Server) isAuthorized(r *http.Request) bool {
	if isLocalhost(r) {
		return true
	}
	s.cfgMu.RLock()
	authEnabled := s.Config.AuthEnabled
	s.cfgMu.RUnlock()
	if !authEnabled {
		return true
	}
	if c, err := r.Cookie("kd_token"); err == nil && s.tokenMatches(c.Value) {
		return true
	}
	if s.tokenMatches(r.Header.Get("X-Token")) {
		return true
	}
	if s.tokenMatches(r.URL.Query().Get("t")) {
		return true
	}
	return false
}

func setAuthCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "kd_token",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   2592000,
	})
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	raw, _ := json.Marshal(data)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func readJSONBody(r *http.Request) map[string]any {
	out := map[string]any{}
	if r.Body == nil {
		return out
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1024*1024))
	_ = dec.Decode(&out)
	return out
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	// Быстрая привязка по QR-коду: /?t=TOKEN -> сохраняем cookie и редирект на /
	if r.Method == http.MethodGet && path == "/" {
		if t := r.URL.Query().Get("t"); t != "" && s.tokenMatches(t) {
			s.cfgMu.RLock()
			tok := s.Config.Token
			s.cfgMu.RUnlock()
			setAuthCookie(w, tok)
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
	}

	// Встроенная статика фронтенда
	if r.Method == http.MethodGet {
		switch path {
		case "/":
			s.serveEmbedded(w, "index.html", "text/html; charset=utf-8")
			return
		case "/styles.css":
			s.serveEmbedded(w, "styles.css", "text/css; charset=utf-8")
			return
		case "/app.js":
			s.serveEmbedded(w, "app.js", "application/javascript; charset=utf-8")
			return
		case "/icon.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Header().Set("Cache-Control", "public, max-age=86400")
			_, _ = w.Write([]byte(iconSVG))
			return
		case "/manifest.json":
			writeJSON(w, 200, map[string]any{
				"name":             "KirillDesk",
				"short_name":       "KirillDesk",
				"start_url":        "/",
				"display":          "standalone",
				"background_color": "#0b1020",
				"theme_color":      "#4f46e5",
				"icons":            []map[string]string{{"src": "/icon.svg", "sizes": "any", "type": "image/svg+xml"}},
			})
			return
		}
	}

	// /api/status (публичный минимум до авторизации)
	if r.Method == http.MethodGet && path == "/api/status" {
		authed := s.isAuthorized(r)
		local := isLocalhost(r)
		s.cfgMu.RLock()
		authEnabled := s.Config.AuthEnabled
		devName := s.Config.DeviceName
		tok := s.Config.Token
		inbox := s.Config.ResolvedInbox()
		s.cfgMu.RUnlock()

		payload := map[string]any{
			"authenticated": authed,
			"auth_enabled":  authEnabled,
			"is_localhost":  local,
			"device_name":   devName,
			"version":       config.Version,
		}
		if authed {
			clients := s.Events.ListClients()
			payload["port"] = s.Port
			payload["ips"] = config.GetLANIPs()
			payload["clients"] = len(clients)
			payload["connected_devices"] = clients
			payload["modules"] = s.Modules.Describe(local)
		}
		if local {
			payload["token"] = tok
			payload["inbox_dir"] = inbox
			payload["autostart"] = syswin.IsAutostartEnabled()
			payload["ram_mb"] = syswin.WorkingSetMB(0)
		}
		writeJSON(w, 200, payload)
		return
	}

	// /api/auth
	if r.Method == http.MethodPost && path == "/api/auth" {
		body := readJSONBody(r)
		cand := fmt.Sprint(body["token"])
		s.cfgMu.RLock()
		authEnabled := s.Config.AuthEnabled
		tok := s.Config.Token
		s.cfgMu.RUnlock()
		if !authEnabled || s.tokenMatches(cand) {
			setAuthCookie(w, tok)
			writeJSON(w, 200, map[string]any{"ok": true})
		} else {
			writeJSON(w, 401, map[string]any{"error": "Неверный код доступа"})
		}
		return
	}

	if !s.isAuthorized(r) {
		writeJSON(w, 401, map[string]any{"error": "Требуется код доступа"})
		return
	}

	switch {
	case r.Method == http.MethodGet && path == "/api/qr.svg":
		if !isLocalhost(r) {
			writeJSON(w, 403, map[string]any{"error": "QR-код доступен только на ПК"})
			return
		}
		ip := r.URL.Query().Get("ip")
		svg, err := qr.RenderSVG(s.BuildPairURL(ip), 3)
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(svg))

	case r.Method == http.MethodGet && path == "/api/files":
		writeJSON(w, 200, map[string]any{"files": s.Store.ListFiles()})

	case r.Method == http.MethodPost && path == "/api/files/upload":
		s.handleUpload(w, r)

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/files/") && strings.HasSuffix(path, "/open"):
		if !isLocalhost(r) {
			writeJSON(w, 403, map[string]any{"error": "Открытие файлов доступно только на ПК"})
			return
		}
		rawName := strings.TrimSuffix(strings.TrimPrefix(path, "/api/files/"), "/open")
		name, _ := url.PathUnescape(rawName)
		target, ok := s.Store.ResolveExistingFile(name)
		if !ok {
			writeJSON(w, 404, map[string]any{"error": "Файл не найден"})
			return
		}
		if err := syswin.OpenPath(target); err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/files/"):
		name, _ := url.PathUnescape(strings.TrimPrefix(path, "/api/files/"))
		s.serveInboxFile(w, r, name)

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/api/files/"):
		name, _ := url.PathUnescape(strings.TrimPrefix(path, "/api/files/"))
		if s.Store.DeleteFile(name) {
			s.Events.Publish("file_deleted", map[string]string{"name": name})
			writeJSON(w, 200, map[string]any{"ok": true})
		} else {
			writeJSON(w, 404, map[string]any{"error": "Файл не найден"})
		}

	case r.Method == http.MethodGet && path == "/api/notes":
		writeJSON(w, 200, map[string]any{"notes": s.Store.ListNotes()})

	case r.Method == http.MethodPost && path == "/api/notes":
		body := readJSONBody(r)
		text := strings.TrimSpace(fmt.Sprint(body["text"]))
		if text == "" || text == "<nil>" {
			writeJSON(w, 400, map[string]any{"error": "Пустая заметка"})
			return
		}
		sender := strings.TrimSpace(fmt.Sprint(body["sender"]))
		if sender == "" || sender == "<nil>" {
			if isLocalhost(r) {
				sender = "ПК"
			} else {
				sender = "Телефон"
			}
		}
		note := s.Store.AddNote(text, sender)
		s.Events.Publish("note_added", map[string]any{"note": note})
		writeJSON(w, 201, map[string]any{"note": note})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/notes/") && strings.HasSuffix(path, "/pin"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/notes/"), "/pin")
		note, ok := s.Store.TogglePinNote(id)
		if !ok {
			writeJSON(w, 404, map[string]any{"error": "Заметка не найдена"})
			return
		}
		s.Events.Publish("notes_changed", map[string]any{})
		writeJSON(w, 200, map[string]any{"note": note})

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/api/notes/"):
		id := strings.TrimPrefix(path, "/api/notes/")
		if s.Store.DeleteNote(id) {
			s.Events.Publish("notes_changed", map[string]any{})
			writeJSON(w, 200, map[string]any{"ok": true})
		} else {
			writeJSON(w, 404, map[string]any{"error": "Заметка не найдена"})
		}

	case r.Method == http.MethodPost && path == "/api/clients/kick":
		if !isLocalhost(r) {
			writeJSON(w, 403, map[string]any{"error": "Сброс подключений доступен только на ПК"})
			return
		}
		s.cfgMu.Lock()
		s.Config.AuthEnabled = true
		s.Config.Token = config.GenerateToken(6)
		tok := s.Config.Token
		_ = config.Save(s.Config, s.ConfigPath)
		s.cfgMu.Unlock()

		kicked := s.Events.KickRemoteClients()
		writeJSON(w, 200, map[string]any{
			"ok":                true,
			"kicked":            kicked,
			"token":             tok,
			"auth_enabled":      true,
			"connected_devices": s.Events.ListClients(),
		})

	case r.Method == http.MethodPost && path == "/api/settings":
		if !isLocalhost(r) {
			writeJSON(w, 403, map[string]any{"error": "Настройки доступны только на ПК"})
			return
		}
		body := readJSONBody(r)
		s.cfgMu.Lock()
		if v, ok := body["auth_enabled"].(bool); ok {
			s.Config.AuthEnabled = v
		}
		if v, ok := body["regenerate_token"].(bool); ok && v {
			s.Config.Token = config.GenerateToken(6)
		}
		authEnabled := s.Config.AuthEnabled
		tok := s.Config.Token
		_ = config.Save(s.Config, s.ConfigPath)
		s.cfgMu.Unlock()
		writeJSON(w, 200, map[string]any{"auth_enabled": authEnabled, "token": tok})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/modules/"):
		parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/api/modules/"), "/"), "/")
		if len(parts) != 2 {
			writeJSON(w, 404, map[string]any{"error": "Маршрут не найден"})
			return
		}
		code, res := s.Modules.RunAction(parts[0], parts[1], readJSONBody(r), isLocalhost(r))
		writeJSON(w, code, res)

	case r.Method == http.MethodGet && path == "/api/events":
		s.handleSSE(w, r)

	default:
		writeJSON(w, 404, map[string]any{"error": "Маршрут не найден"})
	}
}

func (s *Server) serveEmbedded(w http.ResponseWriter, name, contentType string) {
	data, err := webassets.Files.ReadFile(name)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": "Файл не найден"})
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	rawName, _ := url.PathUnescape(r.Header.Get("X-Filename"))
	if rawName == "" {
		rawName = "file.bin"
	}
	sender, _ := url.PathUnescape(r.Header.Get("X-Device"))
	if sender == "" {
		if isLocalhost(r) {
			sender = "ПК"
		} else {
			sender = "Телефон"
		}
	}

	filename, partPath, finalPath, err := s.Store.ReserveUploadPath(rawName)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}

	f, err := os.OpenFile(partPath, os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		_ = os.Remove(partPath)
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}

	buf := make([]byte, 256*1024)
	_, copyErr := io.CopyBuffer(f, r.Body, buf)
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(partPath)
		writeJSON(w, 500, map[string]any{"error": "Передача прервана"})
		return
	}

	entry, err := s.Store.FinalizeUpload(filename, partPath, finalPath, sender)
	if err != nil {
		_ = os.Remove(partPath)
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}

	s.Events.Publish("file_added", map[string]any{"file": entry})
	writeJSON(w, 201, map[string]any{"file": entry})
}

func (s *Server) serveInboxFile(w http.ResponseWriter, r *http.Request, name string) {
	target, ok := s.Store.ResolveExistingFile(name)
	if !ok {
		writeJSON(w, 404, map[string]any{"error": "Файл не найден"})
		return
	}
	f, err := os.Open(target)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": "Файл не найден"})
		return
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	_, mime := storage.GuessKind(st.Name())
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-cache")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(st.Name())))
	}
	// http.ServeContent из stdlib Go нативно поддерживает HTTP Range (206 Partial Content) для видео и аудио
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]any{"error": "Streaming unsupported"})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	local := isLocalhost(r)
	uaDevice, browser := ParseUserAgent(r.UserAgent(), local)
	deviceName := strings.TrimSpace(r.URL.Query().Get("device"))
	if deviceName == "" {
		deviceName = uaDevice
	}
	if runes := []rune(deviceName); len(runes) > 40 {
		deviceName = string(runes[:40])
	}

	cid := strings.TrimSpace(r.URL.Query().Get("cid"))
	if cid == "" {
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		cid = clientIP(r) + ":" + hex.EncodeToString(rnd[:])
	}

	conn := s.Events.Subscribe(cid, clientIP(r), deviceName, browser, local)
	s.Events.BroadcastClients()
	defer func() {
		if s.Events.Unsubscribe(conn) {
			s.Events.BroadcastClients()
		}
	}()

	initRaw, _ := json.Marshal(map[string]any{
		"count":   s.Events.Count(),
		"clients": s.Events.ListClients(),
	})
	_, _ = fmt.Fprintf(w, "event: connected\ndata: %s\n\n", string(initRaw))
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.shutdownCh:
			return
		case <-conn.Done:
			// Доотправляем событие kicked если успело попасть в канал
			select {
			case msg := <-conn.Ch:
				_, _ = io.WriteString(w, msg)
				flusher.Flush()
			default:
			}
			return
		case msg := <-conn.Ch:
			if _, err := io.WriteString(w, msg); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	qrcode "github.com/skip2/go-qrcode"

	"landrop/internal/config"
	"landrop/internal/netinfo"
	"landrop/internal/queue"
	"landrop/internal/winutil"
	"landrop/web"
)

// Clipboard abstracts Windows clipboard access for testability.
type Clipboard interface {
	GetText() (string, error)
	SetText(text string) error
}

// Notifier abstracts desktop toast notifications.
type Notifier interface {
	NotifyFileReceived(names []string, openTarget string)
	NotifyClipboardUpdated(preview, launchURL string)
	NotifyFilesQueued(count int, firstName string)
}

// Pusher abstracts optional ntfy push notifications.
type Pusher interface {
	SendFilePush(serverURL, topic, token, deviceName, filename string, size int64, downloadURL, inboxURL string) error
	SendClipboardPush(serverURL, topic, token, deviceName, text, inboxURL string) error
}

// SystemControl abstracts host OS integration actions for the localhost-only /setup page.
type SystemControl interface {
	CheckFirewall(port int) winutil.FirewallStatus
	ConfigureFirewall(port int, switchPublicToPrivate bool) error
	OpenNetworkSettings() error
	IsSendToInstalled() bool
	SetSendTo(enabled bool) error
	IsAutoStartEnabled() bool
	SetAutoStart(enabled bool) error
	OpenReceiveDir(dir string) error
}

// Options configures a LanDrop HTTP server.
type Options struct {
	Config     *config.Config
	ConfigPath string
	Queue      *queue.Queue
	Clipboard  Clipboard
	Notifier   Notifier
	Pusher     Pusher
	System     SystemControl
	LANIPFunc  func() string
	IconPNG    []byte
}

// Server serves LanDrop's API, Web Inbox, and localhost-only pairing UI.
type Server struct {
	cfgMu      sync.RWMutex
	cfg        *config.Config
	configPath string
	tokenHash  [32]byte
	queue      *queue.Queue
	clipboard  Clipboard
	notifier   Notifier
	pusher     Pusher
	sys        SystemControl
	lanIPFunc  func() string
	iconPNG    []byte
	mux        *http.ServeMux
}

// New constructs a configured Server instance.
func New(opts Options) *Server {
	lanIPFunc := opts.LANIPFunc
	if lanIPFunc == nil {
		lanIPFunc = netinfo.DetectLANIP
	}
	s := &Server{
		cfg:        opts.Config,
		configPath: opts.ConfigPath,
		tokenHash:  sha256.Sum256([]byte(opts.Config.Token)),
		queue:      opts.Queue,
		clipboard:  opts.Clipboard,
		notifier:   opts.Notifier,
		pusher:     opts.Pusher,
		sys:        opts.System,
		lanIPFunc:  lanIPFunc,
		iconPNG:    opts.IconPNG,
		mux:        http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /", s.handleRoot)

	// Localhost-only pairing & internal IPC endpoints.
	s.mux.Handle("GET /setup", s.requireLocalhost(http.HandlerFunc(s.handleSetup)))
	s.mux.Handle("GET /api/internal/status", s.requireLocalhost(s.requireAuth(http.HandlerFunc(s.handleInternalStatus))))
	s.mux.Handle("POST /api/internal/queue", s.requireLocalhost(s.requireAuth(http.HandlerFunc(s.handleInternalQueue))))
	s.mux.Handle("GET /api/internal/setup-state", s.requireLocalhost(http.HandlerFunc(s.handleSetupState)))
	s.mux.Handle("POST /api/internal/firewall", s.requireLocalhost(s.requireSetupCSRF(http.HandlerFunc(s.handleInternalFirewall))))
	s.mux.Handle("POST /api/internal/open-network-settings", s.requireLocalhost(s.requireSetupCSRF(http.HandlerFunc(s.handleOpenNetworkSettings))))
	s.mux.Handle("POST /api/internal/open-receive-dir", s.requireLocalhost(s.requireSetupCSRF(http.HandlerFunc(s.handleOpenReceiveDir))))
	s.mux.Handle("POST /api/internal/send-to", s.requireLocalhost(s.requireSetupCSRF(http.HandlerFunc(s.handleInternalSendTo))))
	s.mux.Handle("POST /api/internal/autostart", s.requireLocalhost(s.requireSetupCSRF(http.HandlerFunc(s.handleInternalAutoStart))))
	s.mux.Handle("POST /api/internal/ntfy", s.requireLocalhost(s.requireSetupCSRF(http.HandlerFunc(s.handleInternalNtfy))))
	s.mux.Handle("POST /api/internal/ntfy-test", s.requireLocalhost(s.requireSetupCSRF(http.HandlerFunc(s.handleInternalNtfyTest))))
	s.mux.Handle("POST /api/internal/device-name", s.requireLocalhost(s.requireSetupCSRF(http.HandlerFunc(s.handleInternalDeviceName))))

	// Authenticated LAN endpoints.
	s.mux.Handle("GET /inbox", s.requireAuth(http.HandlerFunc(s.handleInbox)))
	s.mux.Handle("GET /manifest.json", s.requireAuth(http.HandlerFunc(s.handleManifest)))
	s.mux.Handle("GET /icon.png", s.requireAuth(http.HandlerFunc(s.handleIcon)))

	s.mux.Handle("POST /api/upload", s.requireAuth(http.HandlerFunc(s.handleUpload)))
	s.mux.Handle("GET /api/outbound", s.requireAuth(http.HandlerFunc(s.handleOutboundList)))
	s.mux.Handle("DELETE /api/outbound/{id}", s.requireAuth(http.HandlerFunc(s.handleOutboundDelete)))
	s.mux.Handle("GET /api/download/{id}", s.requireAuth(http.HandlerFunc(s.handleDownload)))

	s.mux.Handle("GET /api/clipboard", s.requireAuth(http.HandlerFunc(s.handleClipboardGet)))
	s.mux.Handle("POST /api/clipboard", s.requireAuth(http.HandlerFunc(s.handleClipboardSet)))
}

// QueueFiles stages files in the outbound queue, triggers a desktop toast, and fires optional ntfy pushes.
func (s *Server) QueueFiles(paths []string) ([]queue.Item, []string) {
	var queued []queue.Item
	var errs []string

	lanIP := s.lanIPFunc()
	baseURL := fmt.Sprintf("http://%s:%d", lanIP, s.cfg.Port)
	inboxURL := fmt.Sprintf("%s/inbox?token=%s", baseURL, url.QueryEscape(s.cfg.Token))

	s.cfgMu.RLock()
	ntfyServer := s.cfg.NtfyServer
	ntfyTopic := strings.TrimSpace(s.cfg.NtfyTopic)
	ntfyToken := s.cfg.NtfyToken
	deviceName := s.displayDeviceNameLocked()
	s.cfgMu.RUnlock()

	for _, p := range paths {
		cleaned := strings.TrimSpace(p)
		if cleaned == "" {
			continue
		}
		item, err := s.queue.Add(cleaned)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", p, err))
			continue
		}
		queued = append(queued, item)

		if s.pusher != nil && ntfyTopic != "" {
			dlURL := fmt.Sprintf("%s/api/download/%s?token=%s", baseURL, item.ID, url.QueryEscape(s.cfg.Token))
			it := item
			go func() {
				_ = s.pusher.SendFilePush(
					ntfyServer,
					ntfyTopic,
					ntfyToken,
					deviceName,
					it.Name,
					it.Size,
					dlURL,
					inboxURL,
				)
			}()
		}
	}

	if len(queued) > 0 && s.notifier != nil {
		s.notifier.NotifyFilesQueued(len(queued), queued[0].Name)
	}
	return queued, errs
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provided := extractToken(r)
		if provided == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		providedHash := sha256.Sum256([]byte(provided))
		if subtle.ConstantTimeCompare(providedHash[:], s.tokenHash[:]) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func extractToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

func (s *Server) requireLocalhost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackRemote(r.RemoteAddr) || !isLoopbackHost(r.Host) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "localhost only"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return false
	}
	host := h
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		host = parsedHost
	} else if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) requireSetupCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-LanDrop-Setup") != "1" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			u, err := url.Parse(origin)
			if err != nil {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
				return
			}
			host := strings.ToLower(u.Hostname())
			if host != "127.0.0.1" && host != "localhost" && host != "::1" {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	// Strip IPv6 zone identifier if present.
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if isLoopbackRemote(r.RemoteAddr) {
		http.Redirect(w, r, "/setup", http.StatusFound)
		return
	}
	target := "/inbox"
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	lanIP := s.lanIPFunc()
	baseURL := fmt.Sprintf("http://%s:%d", lanIP, s.cfg.Port)
	tokEsc := url.QueryEscape(s.cfg.Token)
	inboxURL := fmt.Sprintf("%s/inbox?token=%s", baseURL, tokEsc)
	uploadURLWithToken := fmt.Sprintf("%s/api/upload?token=%s", baseURL, tokEsc)

	qrPNG, err := qrcode.Encode(inboxURL, qrcode.Medium, 256)
	if err != nil {
		http.Error(w, "failed to generate QR code", http.StatusInternalServerError)
		return
	}

	s.cfgMu.RLock()
	deviceName := s.displayDeviceNameLocked()
	s.cfgMu.RUnlock()

	data := struct {
		LANIP              string
		Port               int
		Token              string
		DeviceName         string
		BaseURL            string
		InboxURL           string
		UploadURLWithToken string
		ReceiveDir         string
		ConfigPath         string
		QRDataURI          template.URL
	}{
		LANIP:              lanIP,
		Port:               s.cfg.Port,
		Token:              s.cfg.Token,
		DeviceName:         deviceName,
		BaseURL:            baseURL,
		InboxURL:           inboxURL,
		UploadURLWithToken: uploadURLWithToken,
		ReceiveDir:         s.cfg.ReceiveDir,
		ConfigPath:         s.configPath,
		QRDataURI:          template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(qrPNG)),
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := web.SetupTemplate().Execute(w, data); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	deviceName := s.displayDeviceNameLocked()
	ntfyTopic := strings.TrimSpace(s.cfg.NtfyTopic)
	s.cfgMu.RUnlock()

	lanIP := s.lanIPFunc()
	baseURL := fmt.Sprintf("http://%s:%d", lanIP, s.cfg.Port)
	uploadURLWithToken := fmt.Sprintf("%s/api/upload?token=%s", baseURL, url.QueryEscape(s.cfg.Token))

	data := struct {
		Token              string
		DeviceName         string
		ShortName          string
		UploadURLWithToken string
		NtfyTopic          string
		AuthHeader         string
	}{
		Token:              s.cfg.Token,
		DeviceName:         deviceName,
		ShortName:          shortAppName(deviceName),
		UploadURLWithToken: uploadURLWithToken,
		NtfyTopic:          ntfyTopic,
		AuthHeader:         "Bearer " + s.cfg.Token,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := web.InboxTemplate().Execute(w, data); err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	deviceName := s.displayDeviceNameLocked()
	s.cfgMu.RUnlock()

	tok := url.QueryEscape(s.cfg.Token)
	manifest := map[string]any{
		"name":             fmt.Sprintf("LanDrop (%s)", deviceName),
		"short_name":       shortAppName(deviceName),
		"description":      fmt.Sprintf("Two-way LAN file, link, and clipboard transfer with %s.", deviceName),
		"start_url":        "/inbox?token=" + tok,
		"scope":            "/",
		"display":          "standalone",
		"background_color": "#0b0f19",
		"theme_color":      "#0b0f19",
		"icons": []map[string]string{
			{
				"src":   "/icon.png?token=" + tok,
				"sizes": "192x192",
				"type":  "image/png",
			},
		},
	}
	w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(manifest)
}

func (s *Server) displayDeviceNameLocked() string {
	dn := strings.TrimSpace(s.cfg.DeviceName)
	if dn == "" {
		return "Windows PC"
	}
	return dn
}

func shortAppName(deviceName string) string {
	dn := strings.TrimSpace(deviceName)
	if dn == "" {
		return "LanDrop"
	}
	runes := []rune(dn)
	if len(runes) > 12 {
		return string(runes[:12])
	}
	return dn
}

func (s *Server) handleIcon(w http.ResponseWriter, r *http.Request) {
	if len(s.iconPNG) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(s.iconPNG)
}

func (s *Server) handleOutboundList(w http.ResponseWriter, r *http.Request) {
	lanIP := s.lanIPFunc()
	baseURL := fmt.Sprintf("http://%s:%d", lanIP, s.cfg.Port)
	items := s.queue.List()
	pub := make([]queue.PublicItem, 0, len(items))
	for _, it := range items {
		pub = append(pub, it.ToPublic(baseURL))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"items":  pub,
	})
}

func (s *Server) handleOutboundDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !queue.IsValidID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	if !s.queue.Remove(id) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !queue.IsValidID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	item, ok := s.queue.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "file not found or expired"})
		return
	}

	f, err := os.Open(item.Path)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "file unavailable"})
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "file unavailable"})
		return
	}

	mimeType := item.MIMEType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", formatAttachmentHeader(item.Name))

	// Only increment download count for full/initial requests (skip subsequent Range chunks).
	rangeHdr := r.Header.Get("Range")
	if r.Method == http.MethodGet && (rangeHdr == "" || strings.HasPrefix(rangeHdr, "bytes=0-")) {
		_ = s.queue.IncrementDownloads(item.ID)
	}

	http.ServeContent(w, r, filepath.Base(item.Name), info.ModTime(), f)
}

func formatAttachmentHeader(name string) string {
	dispo := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	if dispo != "" {
		return dispo
	}
	return fmt.Sprintf(`attachment; filename="download"; filename*=UTF-8''%s`, url.PathEscape(name))
}

func (s *Server) handleClipboardGet(w http.ResponseWriter, r *http.Request) {
	if s.clipboard == nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "text": ""})
		return
	}
	text, err := s.clipboard.GetText()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"text":   text,
	})
}

func (s *Server) handleClipboardSet(w http.ResponseWriter, r *http.Request) {
	text, err := readClipboardBody(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if s.clipboard != nil {
		if err := s.clipboard.SetText(text); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	if s.notifier != nil {
		s.notifier.NotifyClipboardUpdated(text, urlIfHTTP(text))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":            "ok",
		"clipboard_updated": true,
	})
}

func readClipboardBody(r *http.Request) (string, error) {
	const maxBytes = 1 << 20 // 1 MiB
	ct := r.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(ct)

	switch mediaType {
	case "application/json":
		var payload struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, maxBytes)).Decode(&payload); err != nil {
			return "", fmt.Errorf("invalid json body: %w", err)
		}
		return payload.Text, nil
	case "application/x-www-form-urlencoded":
		if err := r.ParseForm(); err != nil {
			return "", fmt.Errorf("invalid form body: %w", err)
		}
		for _, key := range []string{"text", "url", "content"} {
			if v := r.FormValue(key); v != "" {
				return v, nil
			}
		}
		return "", nil
	default:
		b, err := io.ReadAll(io.LimitReader(r.Body, maxBytes))
		if err != nil {
			return "", fmt.Errorf("read body: %w", err)
		}
		return string(b), nil
	}
}

func (s *Server) handleInternalStatus(w http.ResponseWriter, r *http.Request) {
	s.cfgMu.RLock()
	deviceName := s.displayDeviceNameLocked()
	s.cfgMu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"port":        s.cfg.Port,
		"lan_ip":      s.lanIPFunc(),
		"device_name": deviceName,
	})
}

func (s *Server) handleInternalQueue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if len(req.Paths) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "paths is required"})
		return
	}

	lanIP := s.lanIPFunc()
	baseURL := fmt.Sprintf("http://%s:%d", lanIP, s.cfg.Port)
	items, errs := s.QueueFiles(req.Paths)
	pub := make([]queue.PublicItem, 0, len(items))
	for _, it := range items {
		pub = append(pub, it.ToPublic(baseURL))
	}
	if errs == nil {
		errs = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"queued": pub,
		"errors": errs,
	})
}

func (s *Server) handleSetupState(w http.ResponseWriter, r *http.Request) {
	fw := winutil.FirewallStatus{NetworkCategory: "Unknown"}
	sendTo := false
	autoStart := false
	if s.sys != nil {
		fw = s.sys.CheckFirewall(s.cfg.Port)
		sendTo = s.sys.IsSendToInstalled()
		autoStart = s.sys.IsAutoStartEnabled()
	}
	s.cfgMu.RLock()
	ntfyTopic := s.cfg.NtfyTopic
	ntfyServer := s.cfg.NtfyServer
	deviceName := s.displayDeviceNameLocked()
	s.cfgMu.RUnlock()

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"lan_ip":             s.lanIPFunc(),
		"port":               s.cfg.Port,
		"device_name":        deviceName,
		"firewall_enabled":   fw.RuleEnabled,
		"network_category":   fw.NetworkCategory,
		"send_to_installed":  sendTo,
		"auto_start_enabled": autoStart,
		"ntfy_topic":         ntfyTopic,
		"ntfy_server":        ntfyServer,
	})
}

func (s *Server) handleInternalFirewall(w http.ResponseWriter, r *http.Request) {
	if s.sys == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "system control unavailable"})
		return
	}
	var req struct {
		SwitchPublicToPrivate bool `json:"switch_public_to_private"`
	}
	if r.Body != nil {
		err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
		if err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
	}
	if err := s.sys.ConfigureFirewall(s.cfg.Port, req.SwitchPublicToPrivate); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	fw := s.sys.CheckFirewall(s.cfg.Port)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ok",
		"firewall_enabled": fw.RuleEnabled,
		"network_category": fw.NetworkCategory,
	})
}

func (s *Server) handleOpenNetworkSettings(w http.ResponseWriter, r *http.Request) {
	if s.sys == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "system control unavailable"})
		return
	}
	if err := s.sys.OpenNetworkSettings(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleOpenReceiveDir(w http.ResponseWriter, r *http.Request) {
	if s.sys == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "system control unavailable"})
		return
	}
	if err := s.sys.OpenReceiveDir(s.cfg.ReceiveDir); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleInternalSendTo(w http.ResponseWriter, r *http.Request) {
	if s.sys == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "system control unavailable"})
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.sys.SetSendTo(req.Enabled); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":            "ok",
		"send_to_installed": s.sys.IsSendToInstalled(),
	})
}

func (s *Server) handleInternalAutoStart(w http.ResponseWriter, r *http.Request) {
	if s.sys == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "system control unavailable"})
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := s.sys.SetAutoStart(req.Enabled); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":             "ok",
		"auto_start_enabled": s.sys.IsAutoStartEnabled(),
	})
}

var ntfyTopicPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (s *Server) handleInternalNtfy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NtfyTopic  string `json:"ntfy_topic"`
		NtfyServer string `json:"ntfy_server"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	topic := strings.TrimSpace(req.NtfyTopic)
	if topic != "" && !ntfyTopicPattern.MatchString(topic) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "topic may only contain letters, numbers, hyphens, and underscores (max 64 chars)"})
		return
	}
	serverURL := strings.TrimRight(strings.TrimSpace(req.NtfyServer), "/")
	if serverURL == "" {
		serverURL = config.DefaultNtfyServer
	}
	u, err := url.Parse(serverURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ntfy server must be a valid http:// or https:// URL"})
		return
	}

	s.cfgMu.Lock()
	s.cfg.NtfyTopic = topic
	s.cfg.NtfyServer = serverURL
	cfgSnapshot := *s.cfg
	s.cfgMu.Unlock()

	if s.configPath != "" {
		if err := config.Save(s.configPath, &cfgSnapshot); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save config: " + err.Error()})
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"ntfy_topic":  topic,
		"ntfy_server": serverURL,
	})
}

func (s *Server) handleInternalNtfyTest(w http.ResponseWriter, r *http.Request) {
	if s.pusher == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "push client unavailable"})
		return
	}
	s.cfgMu.RLock()
	serverURL := s.cfg.NtfyServer
	topic := strings.TrimSpace(s.cfg.NtfyTopic)
	token := s.cfg.NtfyToken
	deviceName := s.displayDeviceNameLocked()
	s.cfgMu.RUnlock()

	if topic == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "set and save a topic name first"})
		return
	}

	lanIP := s.lanIPFunc()
	inboxURL := fmt.Sprintf("http://%s:%d/inbox?token=%s", lanIP, s.cfg.Port, url.QueryEscape(s.cfg.Token))
	msg := "LanDrop push notifications are working! Right-click any file on Windows to send it straight to your iPhone."
	if err := s.pusher.SendClipboardPush(serverURL, topic, token, deviceName, msg, inboxURL); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleInternalDeviceName(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceName string `json:"device_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	cleaned := sanitizeDeviceName(req.DeviceName)
	if cleaned == "" {
		cleaned = config.DefaultDeviceName()
	}

	s.cfgMu.Lock()
	s.cfg.DeviceName = cleaned
	cfgSnapshot := *s.cfg
	s.cfgMu.Unlock()

	if s.configPath != "" {
		if err := config.Save(s.configPath, &cfgSnapshot); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save config: " + err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":      "ok",
		"device_name": cleaned,
	})
}

func sanitizeDeviceName(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	trimmed := strings.TrimSpace(b.String())
	runes := []rune(trimmed)
	if len(runes) > 40 {
		trimmed = strings.TrimSpace(string(runes[:40]))
	}
	return trimmed
}

func urlIfHTTP(s string) string {
	t := strings.TrimSpace(s)
	lower := strings.ToLower(t)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if !strings.ContainsAny(t, " \t\r\n") {
			return t
		}
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

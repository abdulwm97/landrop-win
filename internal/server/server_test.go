package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"landrop/internal/config"
	"landrop/internal/queue"
	"landrop/internal/winutil"
)

type memClipboard struct {
	text string
}

func (m *memClipboard) GetText() (string, error) { return m.text, nil }
func (m *memClipboard) SetText(t string) error {
	m.text = t
	return nil
}

type fakeNotifier struct {
	files     []string
	target    string
	clipText  string
	clipURL   string
	queuedCnt int
}

func (f *fakeNotifier) NotifyFileReceived(names []string, openTarget string) {
	f.files = append(f.files, names...)
	f.target = openTarget
}
func (f *fakeNotifier) NotifyClipboardUpdated(preview, launchURL string) {
	f.clipText = preview
	f.clipURL = launchURL
}
func (f *fakeNotifier) NotifyFilesQueued(count int, _ string) {
	f.queuedCnt += count
}

type fakeSystemControl struct {
	fwStatus     winutil.FirewallStatus
	fwConfigured bool
	fwSwitched   bool
	netOpened    bool
	dirOpened    string
	sendTo       bool
	autoStart    bool
}

func (f *fakeSystemControl) CheckFirewall(_ int) winutil.FirewallStatus { return f.fwStatus }
func (f *fakeSystemControl) ConfigureFirewall(_ int, switchPublicToPrivate bool) error {
	f.fwConfigured = true
	f.fwSwitched = switchPublicToPrivate
	f.fwStatus.RuleEnabled = true
	if switchPublicToPrivate {
		f.fwStatus.NetworkCategory = "Private"
	}
	return nil
}
func (f *fakeSystemControl) OpenNetworkSettings() error {
	f.netOpened = true
	return nil
}
func (f *fakeSystemControl) IsSendToInstalled() bool { return f.sendTo }
func (f *fakeSystemControl) SetSendTo(enabled bool) error {
	f.sendTo = enabled
	return nil
}
func (f *fakeSystemControl) IsAutoStartEnabled() bool { return f.autoStart }
func (f *fakeSystemControl) SetAutoStart(enabled bool) error {
	f.autoStart = enabled
	return nil
}
func (f *fakeSystemControl) OpenReceiveDir(dir string) error {
	f.dirOpened = dir
	return nil
}

type fakePusher struct {
	fileCalls int
	clipCalls int
	lastTopic string
	lastText  string
}

func (p *fakePusher) SendFilePush(_, topic, _, _, _ string, _ int64, _, _ string) error {
	p.fileCalls++
	p.lastTopic = topic
	return nil
}
func (p *fakePusher) SendClipboardPush(_, topic, _, _, text, _ string) error {
	p.clipCalls++
	p.lastTopic = topic
	p.lastText = text
	return nil
}

func newTestServer(t *testing.T) (*Server, *config.Config, *memClipboard, *fakeNotifier, string) {
	t.Helper()
	dir := t.TempDir()
	receiveDir := filepath.Join(dir, "received")
	if err := os.MkdirAll(receiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Port:        8787,
		Token:       "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		DeviceName:  "Home-Desktop",
		ReceiveDir:  receiveDir,
		ExpiryHours: 24,
	}
	q, err := queue.New(filepath.Join(dir, "queue.json"), 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	clip := &memClipboard{text: "initial"}
	notif := &fakeNotifier{}
	srv := New(Options{
		Config:     cfg,
		ConfigPath: filepath.Join(dir, "config.json"),
		Queue:      q,
		Clipboard:  clip,
		Notifier:   notif,
		LANIPFunc:  func() string { return "192.168.1.42" },
		IconPNG:    []byte("png"),
	})
	return srv, cfg, clip, notif, dir
}

func TestAuthMiddleware(t *testing.T) {
	srv, cfg, _, _, _ := newTestServer(t)
	h := srv.Handler()

	// Missing token -> 401
	req := httptest.NewRequest(http.MethodGet, "/api/outbound", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing token, got %d", rr.Code)
	}

	// Wrong token -> 401
	req = httptest.NewRequest(http.MethodGet, "/api/outbound", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong token, got %d", rr.Code)
	}

	// Different length token -> 401
	req = httptest.NewRequest(http.MethodGet, "/api/outbound?token=short", nil)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for short token, got %d", rr.Code)
	}

	// Valid Bearer token -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/outbound", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid Bearer token, got %d", rr.Code)
	}

	// Valid query token -> 200
	req = httptest.NewRequest(http.MethodGet, "/api/outbound?token="+cfg.Token, nil)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid query token, got %d", rr.Code)
	}
}

func TestLocalhostOnlyMiddleware(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t)
	h := srv.Handler()

	// LAN client with spoofed headers must be denied -> 403
	for _, path := range []string{"/setup", "/api/internal/status"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "192.168.1.50:54321"
		req.Host = "127.0.0.1:8787"
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on %s for LAN client, got %d", path, rr.Code)
		}
	}

	// DNS rebinding attempt: loopback peer IP with foreign Host header must be denied -> 403
	for _, path := range []string{"/setup", "/api/internal/setup-state"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Host = "evil.example:8787"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on %s for DNS rebinding Host header, got %d", path, rr.Code)
		}
	}

	// IPv4 and IPv6 loopback with loopback Host headers must succeed -> 200
	cases := []struct {
		remote string
		host   string
	}{
		{"127.0.0.1:12345", "127.0.0.1:8787"},
		{"127.0.0.1:12345", "localhost:8787"},
		{"[::1]:12345", "[::1]:8787"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/setup", nil)
		req.RemoteAddr = tc.remote
		req.Host = tc.host
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 on /setup for remote=%s host=%s, got %d", tc.remote, tc.host, rr.Code)
		}
	}
}

func TestMultipartUploadSanitizationAndCollisions(t *testing.T) {
	srv, cfg, _, notif, _ := newTestServer(t)
	h := srv.Handler()

	upload := func(filename, content string) map[string]any {
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		fw, err := w.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write([]byte(content))
		_ = w.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/upload", &body)
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		req.Header.Set("Content-Type", w.FormDataContentType())
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("upload(%q) returned %d: %s", filename, rr.Code, rr.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	r1 := upload("../../photo.jpg", "img1")
	r2 := upload("photo.jpg", "img2")
	r3 := upload("CON.txt", "reserved")

	if got := r1["saved"].([]any)[0].(string); got != "photo.jpg" {
		t.Fatalf("expected photo.jpg, got %q", got)
	}
	if got := r2["saved"].([]any)[0].(string); got != "photo_1.jpg" {
		t.Fatalf("expected photo_1.jpg, got %q", got)
	}
	if got := r3["saved"].([]any)[0].(string); got != "_CON.txt" {
		t.Fatalf("expected _CON.txt, got %q", got)
	}
	if r1["clipboard_updated"].(bool) {
		t.Fatalf("expected clipboard_updated=false for file upload")
	}
	if len(notif.files) != 3 {
		t.Fatalf("expected 3 notifications, got %d", len(notif.files))
	}

	data, err := os.ReadFile(filepath.Join(cfg.ReceiveDir, "photo_1.jpg"))
	if err != nil || string(data) != "img2" {
		t.Fatalf("unexpected saved content: %q (%v)", string(data), err)
	}
}

func TestUploadTextPlainAndMultipartTextUpdateClipboard(t *testing.T) {
	srv, cfg, clip, notif, _ := newTestServer(t)
	h := srv.Handler()

	// text/plain URL
	req := httptest.NewRequest(http.MethodPost, "/api/upload", strings.NewReader("https://example.com/hello"))
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if clip.text != "https://example.com/hello" {
		t.Fatalf("expected clipboard updated, got %q", clip.text)
	}
	if notif.clipURL != "https://example.com/hello" {
		t.Fatalf("expected toast launch URL, got %q", notif.clipURL)
	}
	if !strings.Contains(rr.Body.String(), `"saved":[]`) {
		t.Fatalf("expected empty saved array in JSON, got %s", rr.Body.String())
	}

	// multipart text field with no file
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("text", "from multipart field")
	_ = mw.Close()
	req = httptest.NewRequest(http.MethodPost, "/api/upload", &body)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if clip.text != "from multipart field" {
		t.Fatalf("expected clipboard updated from multipart text, got %q", clip.text)
	}
}

func TestOutboundQueueDownloadAndDelete(t *testing.T) {
	srv, cfg, _, notif, dir := newTestServer(t)
	h := srv.Handler()

	srcFile := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(srcFile, []byte("hello from pc"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Queue via localhost-only IPC endpoint without Bearer token must be denied -> 401
	qBody, _ := json.Marshal(map[string][]string{"paths": {srcFile}})
	req := httptest.NewRequest(http.MethodPost, "/api/internal/queue", bytes.NewReader(qBody))
	req.RemoteAddr = "127.0.0.1:45678"
	req.Host = "127.0.0.1:8787"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/internal/queue, got %d", rr.Code)
	}

	// Queue via localhost-only IPC endpoint with Bearer token -> 200
	req = httptest.NewRequest(http.MethodPost, "/api/internal/queue", bytes.NewReader(qBody))
	req.RemoteAddr = "127.0.0.1:45678"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("queue failed: %d %s", rr.Code, rr.Body.String())
	}
	if notif.queuedCnt != 1 {
		t.Fatalf("expected queued notification count 1, got %d", notif.queuedCnt)
	}

	// List via /api/outbound and ensure local disk path is NOT leaked.
	req = httptest.NewRequest(http.MethodGet, "/api/outbound", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("outbound list failed: %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), srcFile) {
		t.Fatalf("local path leaked in /api/outbound response: %s", rr.Body.String())
	}

	var listResp struct {
		Items []queue.PublicItem `json:"items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Items) != 1 {
		t.Fatalf("expected 1 queued item, got %d", len(listResp.Items))
	}
	id := listResp.Items[0].ID

	// Download file.
	req = httptest.NewRequest(http.MethodGet, "/api/download/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("download failed: %d %s", rr.Code, rr.Body.String())
	}
	dlBytes, _ := io.ReadAll(rr.Body)
	if string(dlBytes) != "hello from pc" {
		t.Fatalf("unexpected download body: %q", string(dlBytes))
	}
	if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	if !strings.Contains(rr.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("missing attachment Content-Disposition: %q", rr.Header().Get("Content-Disposition"))
	}

	// Verify download count incremented.
	item, ok := srv.queue.Get(id)
	if !ok || item.DownloadCount != 1 {
		t.Fatalf("expected download_count=1, got %+v (ok=%v)", item, ok)
	}

	// Path traversal attempt on download must fail (400 or 404).
	req = httptest.NewRequest(http.MethodGet, "/api/download/..%2Fconfig.json", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest && rr.Code != http.StatusNotFound {
		t.Fatalf("expected 400/404 for traversal download ID, got %d", rr.Code)
	}

	// Delete item.
	req = httptest.NewRequest(http.MethodDelete, "/api/outbound/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete failed: %d", rr.Code)
	}
	if len(srv.queue.List()) != 0 {
		t.Fatalf("expected empty queue after delete")
	}
}

func TestClipboardGetAndSet(t *testing.T) {
	srv, cfg, clip, _, _ := newTestServer(t)
	h := srv.Handler()

	// GET initial
	req := httptest.NewRequest(http.MethodGet, "/api/clipboard", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"initial"`) {
		t.Fatalf("GET clipboard failed: %d %s", rr.Code, rr.Body.String())
	}

	// POST JSON
	req = httptest.NewRequest(http.MethodPost, "/api/clipboard", strings.NewReader(`{"text":"hello json"}`))
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || clip.text != "hello json" {
		t.Fatalf("POST JSON clipboard failed: %d text=%q", rr.Code, clip.text)
	}

	// POST text/plain
	req = httptest.NewRequest(http.MethodPost, "/api/clipboard", strings.NewReader("hello plain"))
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", "text/plain")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || clip.text != "hello plain" {
		t.Fatalf("POST text/plain clipboard failed: %d text=%q", rr.Code, clip.text)
	}
}

func TestInboxAndSetupHTMLRendering(t *testing.T) {
	srv, cfg, _, _, _ := newTestServer(t)
	h := srv.Handler()

	// Setup page from loopback must contain valid data URI QR image and no ZgotmplZ.
	req := httptest.NewRequest(http.MethodGet, "/setup", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /setup failed: %d", rr.Code)
	}
	setupHTML := rr.Body.String()
	if !strings.Contains(setupHTML, `src="data:image/png;base64,`) {
		t.Fatalf("expected /setup to render base64 QR data URI")
	}
	if strings.Contains(setupHTML, "ZgotmplZ") {
		t.Fatalf("found filtered ZgotmplZ marker in /setup HTML")
	}
	if !strings.Contains(setupHTML, "Allow on Private Network") || !strings.Contains(setupHTML, `<details class="advanced">`) {
		t.Fatalf("expected Golden Path setup controls and collapsed advanced section in /setup HTML")
	}
	if !strings.Contains(setupHTML, "deviceNameInput") || !strings.Contains(setupHTML, "Send to Home-Desktop") {
		t.Fatalf("expected inline PC name editor and Golden Path Shortcut card in /setup HTML")
	}
	if !strings.Contains(setupHTML, "Home-Desktop") {
		t.Fatalf("expected device_name Home-Desktop in /setup HTML")
	}

	// Inbox page with valid Bearer token must embed JS-quoted token cleanly (no double-quoting) and show device_name + Setup Helper.
	req = httptest.NewRequest(http.MethodGet, "/inbox", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /inbox failed: %d", rr.Code)
	}
	inboxHTML := rr.Body.String()
	wantTokenLine := `const TOKEN = "` + cfg.Token + `";`
	if !strings.Contains(inboxHTML, wantTokenLine) {
		t.Fatalf("expected %s in /inbox HTML", wantTokenLine)
	}
	if !strings.Contains(inboxHTML, "Home-Desktop") || !strings.Contains(inboxHTML, "Setup on This iPhone") {
		t.Fatalf("expected device_name and Setup on This iPhone helper in /inbox HTML")
	}
	if strings.Contains(inboxHTML, `\"`+cfg.Token) {
		t.Fatalf("token was double-quoted in /inbox HTML")
	}

	// Manifest JSON must be valid and include device_name.
	req = httptest.NewRequest(http.MethodGet, "/manifest.json", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /manifest.json failed: %d", rr.Code)
	}
	var manifest map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("invalid manifest JSON: %v", err)
	}
	if manifest["name"] != "LanDrop (Home-Desktop)" || manifest["short_name"] != "Home-Desktop" {
		t.Fatalf("unexpected manifest names: %+v", manifest)
	}
}

func TestInternalStatusRequiresAuth(t *testing.T) {
	srv, cfg, _, _, _ := newTestServer(t)
	h := srv.Handler()

	// Unauthenticated /api/internal/status from loopback -> 401 (shared-PC isolation).
	req := httptest.NewRequest(http.MethodGet, "/api/internal/status", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/internal/status, got %d", rr.Code)
	}

	// Wrong token -> 401.
	req = httptest.NewRequest(http.MethodGet, "/api/internal/status", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Authorization", "Bearer other-user-token")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong token on /api/internal/status, got %d", rr.Code)
	}

	// Valid token -> 200 with device_name.
	req = httptest.NewRequest(http.MethodGet, "/api/internal/status", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"device_name":"Home-Desktop"`) {
		t.Fatalf("expected 200 with device_name, got %d %s", rr.Code, rr.Body.String())
	}
}

func TestSetupStateAndControlEndpoints(t *testing.T) {
	srv, cfg, _, _, dir := newTestServer(t)
	sys := &fakeSystemControl{
		fwStatus: winutil.FirewallStatus{RuleEnabled: false, NetworkCategory: "Public"},
	}
	srv.sys = sys
	h := srv.Handler()

	// GET setup-state from loopback.
	req := httptest.NewRequest(http.MethodGet, "/api/internal/setup-state", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("setup-state failed: %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"network_category":"Public"`) || !strings.Contains(rr.Body.String(), `"firewall_enabled":false`) {
		t.Fatalf("unexpected setup-state body: %s", rr.Body.String())
	}

	// Missing X-LanDrop-Setup header -> 403.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/firewall", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF header, got %d", rr.Code)
	}

	// Cross-site Origin -> 403.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/firewall", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	req.Header.Set("Origin", "https://evil.example")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site origin, got %d", rr.Code)
	}

	// Non-loopback client -> 403.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/firewall", nil)
	req.RemoteAddr = "192.168.1.55:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for LAN client, got %d", rr.Code)
	}

	// Valid firewall configure request (empty body -> switch_public_to_private defaults to false).
	req = httptest.NewRequest(http.MethodPost, "/api/internal/firewall", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	req.Header.Set("Origin", "http://127.0.0.1:8787")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !sys.fwConfigured || sys.fwSwitched || !strings.Contains(rr.Body.String(), `"firewall_enabled":true`) {
		t.Fatalf("firewall endpoint (empty body) failed: %d switched=%v %s", rr.Code, sys.fwSwitched, rr.Body.String())
	}

	// Valid firewall configure request with switch_public_to_private: true.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/firewall", strings.NewReader(`{"switch_public_to_private":true}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	req.Header.Set("Origin", "http://127.0.0.1:8787")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !sys.fwSwitched || !strings.Contains(rr.Body.String(), `"network_category":"Private"`) {
		t.Fatalf("firewall endpoint (switch_public_to_private) failed: %d switched=%v %s", rr.Code, sys.fwSwitched, rr.Body.String())
	}

	// Valid open-network-settings and open-receive-dir.
	for _, path := range []string{"/api/internal/open-network-settings", "/api/internal/open-receive-dir"} {
		req = httptest.NewRequest(http.MethodPost, path, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Host = "127.0.0.1:8787"
		req.Header.Set("X-LanDrop-Setup", "1")
		rr = httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s failed: %d %s", path, rr.Code, rr.Body.String())
		}
	}
	if !sys.netOpened || sys.dirOpened != cfg.ReceiveDir {
		t.Fatalf("expected netOpened=true and dirOpened=%q (got %v, %q, temp=%q)", cfg.ReceiveDir, sys.netOpened, sys.dirOpened, dir)
	}

	// Valid send-to and autostart toggles.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/send-to", strings.NewReader(`{"enabled":true}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !sys.sendTo {
		t.Fatalf("send-to failed: %d %s", rr.Code, rr.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/internal/autostart", strings.NewReader(`{"enabled":true}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !sys.autoStart {
		t.Fatalf("autostart failed: %d %s", rr.Code, rr.Body.String())
	}
}

func TestNtfySetupAndTestEndpoints(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t)
	pusher := &fakePusher{}
	srv.pusher = pusher
	h := srv.Handler()

	// Test push before topic is configured -> 400.
	req := httptest.NewRequest(http.MethodPost, "/api/internal/ntfy-test", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when ntfy topic empty, got %d %s", rr.Code, rr.Body.String())
	}

	// Missing CSRF header -> 403.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/ntfy", strings.NewReader(`{"ntfy_topic":"landrop-abc123"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF header, got %d", rr.Code)
	}

	// Invalid topic characters -> 400.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/ntfy", strings.NewReader(`{"ntfy_topic":"bad topic/name"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid topic chars, got %d %s", rr.Code, rr.Body.String())
	}

	// Valid topic save -> 200 and persisted.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/ntfy", strings.NewReader(`{"ntfy_topic":"landrop-abc123"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"ntfy_topic":"landrop-abc123"`) {
		t.Fatalf("save ntfy failed: %d %s", rr.Code, rr.Body.String())
	}

	// Setup-state reflects saved topic.
	req = httptest.NewRequest(http.MethodGet, "/api/internal/setup-state", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"ntfy_topic":"landrop-abc123"`) {
		t.Fatalf("setup-state missing saved topic: %d %s", rr.Code, rr.Body.String())
	}

	// Test notification now succeeds.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/ntfy-test", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || pusher.clipCalls != 1 || pusher.lastTopic != "landrop-abc123" {
		t.Fatalf("ntfy-test failed: %d calls=%d topic=%q %s", rr.Code, pusher.clipCalls, pusher.lastTopic, rr.Body.String())
	}
}

func TestDeviceNameEndpoint(t *testing.T) {
	srv, _, _, _, _ := newTestServer(t)
	h := srv.Handler()

	// Missing CSRF header -> 403.
	req := httptest.NewRequest(http.MethodPost, "/api/internal/device-name", strings.NewReader(`{"device_name":"Office"}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF header, got %d", rr.Code)
	}

	// Valid rename strips control chars and persists.
	req = httptest.NewRequest(http.MethodPost, "/api/internal/device-name", strings.NewReader(`{"device_name":"  Work\nLaptop\t  "}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"device_name":"WorkLaptop"`) {
		t.Fatalf("rename failed: %d %s", rr.Code, rr.Body.String())
	}

	// Empty name resets to DefaultDeviceName().
	req = httptest.NewRequest(http.MethodPost, "/api/internal/device-name", strings.NewReader(`{"device_name":"   "}`))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Host = "127.0.0.1:8787"
	req.Header.Set("X-LanDrop-Setup", "1")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	want := config.DefaultDeviceName()
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"device_name":"`+want+`"`) {
		t.Fatalf("reset name failed: %d want=%q body=%s", rr.Code, want, rr.Body.String())
	}
}

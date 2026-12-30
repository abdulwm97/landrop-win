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

	// IPv4 and IPv6 loopback must succeed -> 200
	for _, addr := range []string{"127.0.0.1:12345", "[::1]:12345"} {
		req := httptest.NewRequest(http.MethodGet, "/setup", nil)
		req.RemoteAddr = addr
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 on /setup for %s, got %d", addr, rr.Code)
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

	// Queue via localhost-only IPC endpoint.
	qBody, _ := json.Marshal(map[string][]string{"paths": {srcFile}})
	req := httptest.NewRequest(http.MethodPost, "/api/internal/queue", bytes.NewReader(qBody))
	req.RemoteAddr = "127.0.0.1:45678"
	rr := httptest.NewRecorder()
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

	// Inbox page with valid Bearer token must embed JS-quoted token cleanly (no double-quoting).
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
	if strings.Contains(inboxHTML, `\"`+cfg.Token) {
		t.Fatalf("token was double-quoted in /inbox HTML")
	}
}

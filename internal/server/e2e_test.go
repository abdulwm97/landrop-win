package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"landrop/internal/config"
	"landrop/internal/queue"
	"landrop/internal/sanitize"
	"landrop/internal/winutil"
)

func newNamedTestServer(t *testing.T, port int, token, lanIP string) (*Server, *config.Config, *memClipboard, string) {
	t.Helper()
	dir := t.TempDir()
	receiveDir := filepath.Join(dir, "received")
	if err := os.MkdirAll(receiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		Port:        port,
		Token:       token,
		ReceiveDir:  receiveDir,
		ExpiryHours: 24,
		NtfyServer:  config.DefaultNtfyServer,
	}
	q, err := queue.New(filepath.Join(dir, "queue.json"), 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	clip := &memClipboard{}
	sys := &fakeSystemControl{fwStatus: winutil.FirewallStatus{RuleEnabled: true, NetworkCategory: "Private"}}
	srv := New(Options{
		Config:     cfg,
		ConfigPath: filepath.Join(dir, "config.json"),
		Queue:      q,
		Clipboard:  clip,
		Notifier:   &fakeNotifier{},
		Pusher:     &fakePusher{},
		System:     sys,
		LANIPFunc:  func() string { return lanIP },
		IconPNG:    []byte("png"),
	})
	return srv, cfg, clip, dir
}

func TestE2ESecurityMatrix(t *testing.T) {
	srv, cfg, clip, dir := newNamedTestServer(
		t,
		8787,
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"192.168.1.10",
	)
	h := srv.Handler()

	// Seed an outbound XSS HTML file so download headers can be verified.
	xssFile := filepath.Join(dir, "payload.html")
	if err := os.WriteFile(xssFile, []byte("<script>alert(1)</script>"), 0o644); err != nil {
		t.Fatal(err)
	}
	queued, errs := srv.QueueFiles([]string{xssFile})
	if len(errs) != 0 || len(queued) != 1 {
		t.Fatalf("QueueFiles failed: queued=%d errs=%v", len(queued), errs)
	}
	xssID := queued[0].ID

	// 1. Auth matrix across every protected LAN endpoint.
	protectedRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/inbox"},
		{http.MethodGet, "/manifest.json"},
		{http.MethodGet, "/icon.png"},
		{http.MethodPost, "/api/upload"},
		{http.MethodGet, "/api/outbound"},
		{http.MethodGet, "/api/download/" + xssID},
		{http.MethodDelete, "/api/outbound/" + xssID},
		{http.MethodGet, "/api/clipboard"},
		{http.MethodPost, "/api/clipboard"},
	}
	badAuthHeaders := []string{
		"",
		"Bearer ",
		"Bearer wrong",
		"Bearer " + cfg.Token[:16],
		"Basic dXNlcjpwYXNz",
	}
	for _, rt := range protectedRoutes {
		for _, authHdr := range badAuthHeaders {
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader("x"))
			req.RemoteAddr = "192.168.1.50:50000"
			if authHdr != "" {
				req.Header.Set("Authorization", authHdr)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusUnauthorized {
				t.Errorf("%s %s with auth=%q returned %d, want 401", rt.method, rt.path, authHdr, rr.Code)
			}
		}
	}

	// 2. Unauthenticated POST /api/internal/queue from loopback -> 401.
	req := httptest.NewRequest(http.MethodPost, "/api/internal/queue", strings.NewReader(`{"paths":["`+filepath.ToSlash(xssFile)+`"]}`))
	req.RemoteAddr = "127.0.0.1:45678"
	req.Host = "127.0.0.1:8787"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/internal/queue returned %d, want 401", rr.Code)
	}

	// 3. Localhost isolation (spoofed X-Forwarded-For) and DNS rebinding (foreign Host).
	localhostPaths := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/setup"},
		{http.MethodGet, "/api/internal/status"},
		{http.MethodGet, "/api/internal/setup-state"},
		{http.MethodPost, "/api/internal/firewall"},
		{http.MethodPost, "/api/internal/send-to"},
		{http.MethodPost, "/api/internal/autostart"},
		{http.MethodPost, "/api/internal/ntfy"},
		{http.MethodPost, "/api/internal/ntfy-test"},
		{http.MethodPost, "/api/internal/open-network-settings"},
		{http.MethodPost, "/api/internal/open-receive-dir"},
		{http.MethodPost, "/api/internal/queue"},
	}
	for _, lp := range localhostPaths {
		// LAN client spoofing X-Forwarded-For + Host
		r1 := httptest.NewRequest(lp.method, lp.path, nil)
		r1.RemoteAddr = "192.168.1.99:55555"
		r1.Host = "127.0.0.1:8787"
		r1.Header.Set("X-Forwarded-For", "127.0.0.1")
		r1.Header.Set("X-LanDrop-Setup", "1")
		rr1 := httptest.NewRecorder()
		h.ServeHTTP(rr1, r1)
		if rr1.Code != http.StatusForbidden {
			t.Errorf("LAN spoof on %s %s returned %d, want 403", lp.method, lp.path, rr1.Code)
		}

		// DNS rebinding: loopback RemoteAddr + foreign Host
		r2 := httptest.NewRequest(lp.method, lp.path, nil)
		r2.RemoteAddr = "127.0.0.1:55555"
		r2.Host = "attacker.example:8787"
		r2.Header.Set("X-LanDrop-Setup", "1")
		rr2 := httptest.NewRecorder()
		h.ServeHTTP(rr2, r2)
		if rr2.Code != http.StatusForbidden {
			t.Errorf("DNS rebind on %s %s returned %d, want 403", lp.method, lp.path, rr2.Code)
		}
	}

	// 4. Setup CSRF checks across all mutating setup endpoints.
	csrfPaths := []string{
		"/api/internal/firewall",
		"/api/internal/send-to",
		"/api/internal/autostart",
		"/api/internal/ntfy",
		"/api/internal/ntfy-test",
		"/api/internal/open-network-settings",
		"/api/internal/open-receive-dir",
	}
	for _, p := range csrfPaths {
		// Missing custom header -> 403
		r1 := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{}`))
		r1.RemoteAddr = "127.0.0.1:12345"
		r1.Host = "127.0.0.1:8787"
		rr1 := httptest.NewRecorder()
		h.ServeHTTP(rr1, r1)
		if rr1.Code != http.StatusForbidden {
			t.Errorf("missing CSRF header on %s returned %d, want 403", p, rr1.Code)
		}

		// Foreign Origin -> 403
		r2 := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{}`))
		r2.RemoteAddr = "127.0.0.1:12345"
		r2.Host = "127.0.0.1:8787"
		r2.Header.Set("X-LanDrop-Setup", "1")
		r2.Header.Set("Origin", "https://evil.example")
		rr2 := httptest.NewRecorder()
		h.ServeHTTP(rr2, r2)
		if rr2.Code != http.StatusForbidden {
			t.Errorf("foreign Origin on %s returned %d, want 403", p, rr2.Code)
		}
	}

	// 5. Path traversal, Windows reserved names, and special characters on upload.
	nastyNames := []string{
		"../../../Windows/win.ini",
		`..\..\evil.bat`,
		"CON.txt",
		"NUL",
		"COM1.tar.gz",
		"LPT9",
		"<script>alert(1)</script>.html",
		"trailing...   ",
	}
	for _, raw := range nastyNames {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("file", raw)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write([]byte("payload"))
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/upload", &body)
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("upload(%q) returned %d: %s", raw, rr.Code, rr.Body.String())
		}
		var resp struct {
			Saved []string `json:"saved"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Saved) != 1 {
			t.Fatalf("upload(%q) saved=%v", raw, resp.Saved)
		}
		fullPath := filepath.Join(cfg.ReceiveDir, resp.Saved[0])
		if !sanitize.IsSafeSubpath(cfg.ReceiveDir, fullPath) {
			t.Fatalf("upload(%q) escaped receive_dir: %q", raw, fullPath)
		}
	}

	// 6. Stored-XSS download defense headers.
	req = httptest.NewRequest(http.MethodGet, "/api/download/"+xssID, nil)
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("download XSS fixture failed: %d", rr.Code)
	}
	if !strings.HasPrefix(strings.ToLower(rr.Header().Get("Content-Disposition")), "attachment") {
		t.Fatalf("expected attachment Content-Disposition, got %q", rr.Header().Get("Content-Disposition"))
	}
	if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff")
	}

	// 7. Download ID traversal attempts -> 400, 404, or ServeMux 307 canonical redirect to a 404 path.
	for _, badID := range []string{"..%2Fconfig.json", "../../etc/passwd", "not-hex", strings.Repeat("Z", 32)} {
		req := httptest.NewRequest(http.MethodGet, "/api/download/"+badID, nil)
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code == http.StatusTemporaryRedirect {
			loc := rr.Header().Get("Location")
			follow := httptest.NewRequest(http.MethodGet, loc, nil)
			follow.Header.Set("Authorization", "Bearer "+cfg.Token)
			followRR := httptest.NewRecorder()
			h.ServeHTTP(followRR, follow)
			if followRR.Code != http.StatusNotFound {
				t.Errorf("bad download ID %q redirected to %q returning %d, want 404", badID, loc, followRR.Code)
			}
			continue
		}
		if rr.Code != http.StatusBadRequest && rr.Code != http.StatusNotFound {
			t.Errorf("bad download ID %q returned %d, want 400/404/307->404", badID, rr.Code)
		}
	}

	// 8. Oversized clipboard payload (>1.5 MiB) is safely capped at 1 MiB.
	hugeText := strings.Repeat("A", 1536*1024)
	req = httptest.NewRequest(http.MethodPost, "/api/upload", strings.NewReader(hugeText))
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", "text/plain")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("oversized text upload returned %d", rr.Code)
	}
	if len(clip.text) != 1<<20 {
		t.Fatalf("expected clipboard capped at 1 MiB (%d), got %d", 1<<20, len(clip.text))
	}

	// 9. Malicious ntfy topic / server URL validation -> 400.
	badNtfyBodies := []string{
		`{"ntfy_topic":"../other"}`,
		`{"ntfy_topic":"bad topic"}`,
		`{"ntfy_topic":"a\r\nX-Inject: 1"}`,
		`{"ntfy_topic":"valid-topic","ntfy_server":"file:///etc/passwd"}`,
		`{"ntfy_topic":"valid-topic","ntfy_server":"javascript:alert(1)"}`,
	}
	for _, b := range badNtfyBodies {
		req := httptest.NewRequest(http.MethodPost, "/api/internal/ntfy", strings.NewReader(b))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Host = "127.0.0.1:8787"
		req.Header.Set("X-LanDrop-Setup", "1")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("bad ntfy payload %s returned %d, want 400", b, rr.Code)
		}
	}
}

func TestE2EMultiDeviceAndHouseholdScenarios(t *testing.T) {
	// Scenario A & C: Two completely isolated Windows PCs / household members on the same LAN.
	pc1, cfg1, clip1, dir1 := newNamedTestServer(
		t,
		8787,
		"1111111111111111111111111111111111111111111111111111111111111111",
		"192.168.1.10",
	)
	pc2, cfg2, clip2, dir2 := newNamedTestServer(
		t,
		8788,
		"2222222222222222222222222222222222222222222222222222222222222222",
		"192.168.1.20",
	)

	h1 := pc1.Handler()
	h2 := pc2.Handler()

	// Seed independent files & clipboards for Alice (PC-1) and Bob (PC-2).
	aliceFile := filepath.Join(dir1, "alice-doc.txt")
	bobFile := filepath.Join(dir2, "bob-doc.txt")
	_ = os.WriteFile(aliceFile, []byte("alice secret"), 0o644)
	_ = os.WriteFile(bobFile, []byte("bob secret"), 0o644)
	aliceItems, _ := pc1.QueueFiles([]string{aliceFile})
	bobItems, _ := pc2.QueueFiles([]string{bobFile})
	_ = clip1.SetText("alice clipboard")
	_ = clip2.SetText("bob clipboard")

	// Cross-tenant isolation: PC-1 token must fail on PC-2 and vice versa.
	crossChecks := []struct {
		handler http.Handler
		token   string
		path    string
		name    string
	}{
		{h2, cfg1.Token, "/api/outbound", "alice->bob outbound"},
		{h2, cfg1.Token, "/api/clipboard", "alice->bob clipboard"},
		{h2, cfg1.Token, "/api/download/" + bobItems[0].ID, "alice->bob download"},
		{h1, cfg2.Token, "/api/outbound", "bob->alice outbound"},
		{h1, cfg2.Token, "/api/clipboard", "bob->alice clipboard"},
		{h1, cfg2.Token, "/api/download/" + aliceItems[0].ID, "bob->alice download"},
	}
	for _, cc := range crossChecks {
		req := httptest.NewRequest(http.MethodGet, cc.path, nil)
		req.Header.Set("Authorization", "Bearer "+cc.token)
		rr := httptest.NewRecorder()
		cc.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("%s returned %d, want 401", cc.name, rr.Code)
		}
	}

	// Single iPhone talking independently to both PC-1 and PC-2 works cleanly.
	for _, pair := range []struct {
		handler http.Handler
		token   string
		want    string
	}{
		{h1, cfg1.Token, "alice clipboard"},
		{h2, cfg2.Token, "bob clipboard"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/clipboard", nil)
		req.Header.Set("Authorization", "Bearer "+pair.token)
		rr := httptest.NewRecorder()
		pair.handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), pair.want) {
			t.Fatalf("expected %q, got %d %s", pair.want, rr.Code, rr.Body.String())
		}
	}

	// Scenario B: Multiple iPhones concurrently uploading identically named photos to 1 PC.
	const workers = 10
	var wg sync.WaitGroup
	savedNames := make([]string, workers)
	errCh := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := fmt.Sprintf("iphone-photo-payload-%d", idx)
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			fw, err := mw.CreateFormFile("file", "IMG_0001.HEIC")
			if err != nil {
				errCh <- err
				return
			}
			_, _ = fw.Write([]byte(payload))
			_ = mw.Close()

			req := httptest.NewRequest(http.MethodPost, "/api/upload", &body)
			req.Header.Set("Authorization", "Bearer "+cfg1.Token)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			rr := httptest.NewRecorder()
			h1.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				errCh <- fmt.Errorf("worker %d status %d: %s", idx, rr.Code, rr.Body.String())
				return
			}
			var resp struct {
				Saved []string `json:"saved"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || len(resp.Saved) != 1 {
				errCh <- fmt.Errorf("worker %d invalid response: %s", idx, rr.Body.String())
				return
			}
			savedNames[idx] = resp.Saved[0]
			data, err := os.ReadFile(filepath.Join(cfg1.ReceiveDir, resp.Saved[0]))
			if err != nil || string(data) != payload {
				errCh <- fmt.Errorf("worker %d data mismatch: got %q err=%v", idx, string(data), err)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	seen := make(map[string]bool)
	for _, n := range savedNames {
		if seen[n] {
			t.Fatalf("duplicate saved filename across concurrent uploads: %q", n)
		}
		seen[n] = true
	}

	// Multiple iPhones concurrently downloading the same staged PC file + partial Range request.
	rangeSrc := filepath.Join(dir1, "shared.bin")
	sharedData := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.WriteFile(rangeSrc, sharedData, 0o644); err != nil {
		t.Fatal(err)
	}
	sharedItems, _ := pc1.QueueFiles([]string{rangeSrc})
	sharedID := sharedItems[0].ID

	// 2 full concurrent downloads.
	var dlWG sync.WaitGroup
	dlErrCh := make(chan error, 2)
	for i := 0; i < 2; i++ {
		dlWG.Add(1)
		go func() {
			defer dlWG.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/download/"+sharedID, nil)
			req.Header.Set("Authorization", "Bearer "+cfg1.Token)
			rr := httptest.NewRecorder()
			h1.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				dlErrCh <- fmt.Errorf("download status %d", rr.Code)
				return
			}
			b, _ := io.ReadAll(rr.Body)
			if !bytes.Equal(b, sharedData) {
				dlErrCh <- fmt.Errorf("download content mismatch")
			}
		}()
	}
	dlWG.Wait()
	close(dlErrCh)
	for err := range dlErrCh {
		t.Fatal(err)
	}

	// Partial mid-file Range request must return 206 and NOT bump download_count.
	rangeReq := httptest.NewRequest(http.MethodGet, "/api/download/"+sharedID, nil)
	rangeReq.Header.Set("Authorization", "Bearer "+cfg1.Token)
	rangeReq.Header.Set("Range", "bytes=10-19")
	rangeRR := httptest.NewRecorder()
	h1.ServeHTTP(rangeRR, rangeReq)
	if rangeRR.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content, got %d", rangeRR.Code)
	}
	if got := rangeRR.Body.String(); got != "ABCDEFGHIJ" {
		t.Fatalf("expected range slice ABCDEFGHIJ, got %q", got)
	}

	item, ok := pc1.queue.Get(sharedID)
	if !ok || item.DownloadCount != 2 {
		t.Fatalf("expected download_count=2 (ignoring mid-file Range), got %+v (ok=%v)", item, ok)
	}
}

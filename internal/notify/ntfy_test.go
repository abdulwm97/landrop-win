package notify

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNtfySendFilePush(t *testing.T) {
	var gotMethod, gotPath, gotTitle, gotClick, gotAuth, gotBody, gotActions string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.EscapedPath()
		gotTitle = r.Header.Get("Title")
		gotClick = r.Header.Get("Click")
		gotAuth = r.Header.Get("Authorization")
		gotActions = r.Header.Get("Actions")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := NewNtfyClient()
	err := client.SendFilePush(
		srv.URL,
		"my secret/topic",
		"ntfy-tok-123",
		"Work-PC",
		"report.pdf",
		2048,
		"http://192.168.1.10:8787/api/download/abc?token=xyz",
		"http://192.168.1.10:8787/inbox?token=xyz",
	)
	if err != nil {
		t.Fatalf("SendFilePush failed: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("expected POST, got %s", gotMethod)
	}
	if gotPath != "/my%20secret%2Ftopic" {
		t.Fatalf("unexpected escaped path: %q", gotPath)
	}
	if gotTitle != "LanDrop (Work-PC): report.pdf" {
		t.Fatalf("unexpected Title: %q", gotTitle)
	}
	if gotClick != "http://192.168.1.10:8787/api/download/abc?token=xyz" {
		t.Fatalf("unexpected Click header: %q", gotClick)
	}
	if gotAuth != "Bearer ntfy-tok-123" {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	if !strings.Contains(gotActions, "Download") || !strings.Contains(gotActions, "Open Inbox") {
		t.Fatalf("unexpected Actions header: %q", gotActions)
	}
	if !strings.Contains(gotBody, "report.pdf (2.0 KB)") {
		t.Fatalf("unexpected body: %q", gotBody)
	}
}

func TestNtfyNon2xxReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	client := NewNtfyClient()
	if err := client.SendClipboardPush(srv.URL, "topic", "", "Work-PC", "hello", "http://192.168.1.10:8787/inbox"); err == nil {
		t.Fatalf("expected error on 500 status")
	}
}

func TestNtfySkipsEmptyTopic(t *testing.T) {
	client := NewNtfyClient()
	if err := client.SendFilePush("http://127.0.0.1:1", "", "", "Work-PC", "a.txt", 10, "", ""); err != nil {
		t.Fatalf("expected nil when topic is empty, got %v", err)
	}
}

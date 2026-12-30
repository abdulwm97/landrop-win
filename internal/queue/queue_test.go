package queue

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestQueueLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	storage := filepath.Join(dir, "queue.json")
	fileA := filepath.Join(dir, "alpha.txt")
	fileB := filepath.Join(dir, "beta.jpg")
	if err := os.WriteFile(fileA, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("image-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	q, err := New(storage, 24*time.Hour)
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	q.nowFunc = func() time.Time { return now }

	// Reject directory.
	if _, err := q.Add(dir); err == nil {
		t.Fatalf("expected Add(dir) to fail")
	}

	itemA, err := q.Add(fileA)
	if err != nil {
		t.Fatalf("Add fileA failed: %v", err)
	}
	now = now.Add(time.Minute)
	itemB, err := q.Add(fileB)
	if err != nil {
		t.Fatalf("Add fileB failed: %v", err)
	}

	items := q.List()
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	if items[0].ID != itemB.ID || items[1].ID != itemA.ID {
		t.Fatalf("expected newest-first order [beta, alpha], got [%s, %s]", items[0].Name, items[1].Name)
	}

	if err := q.IncrementDownloads(itemA.ID); err != nil {
		t.Fatalf("IncrementDownloads failed: %v", err)
	}

	// Reload from disk and verify persistence.
	q2, err := New(storage, 24*time.Hour)
	if err != nil {
		t.Fatalf("reload New failed: %v", err)
	}
	q2.nowFunc = func() time.Time { return now }
	gotA, ok := q2.Get(itemA.ID)
	if !ok {
		t.Fatalf("expected itemA after reload")
	}
	if gotA.DownloadCount != 1 {
		t.Fatalf("expected DownloadCount=1, got %d", gotA.DownloadCount)
	}

	// Invalid IDs must be rejected.
	if _, ok := q2.Get("../config.json"); ok {
		t.Fatalf("expected invalid ID to be rejected")
	}
	if _, ok := q2.Get("ZZZZ"); ok {
		t.Fatalf("expected non-hex ID to be rejected")
	}

	// Expiry pruning.
	q2.nowFunc = func() time.Time { return now.Add(25 * time.Hour) }
	if len(q2.List()) != 0 {
		t.Fatalf("expected all items expired")
	}
}

func TestQueueRemoveKeepsUnderlyingFile(t *testing.T) {
	dir := t.TempDir()
	storage := filepath.Join(dir, "queue.json")
	fileA := filepath.Join(dir, "keepme.txt")
	if err := os.WriteFile(fileA, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	q, err := New(storage, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	item, err := q.Add(fileA)
	if err != nil {
		t.Fatal(err)
	}
	if !q.Remove(item.ID) {
		t.Fatalf("expected Remove to return true")
	}
	if q.Remove(item.ID) {
		t.Fatalf("expected second Remove to return false")
	}
	if _, err := os.Stat(fileA); err != nil {
		t.Fatalf("underlying file should still exist: %v", err)
	}
}

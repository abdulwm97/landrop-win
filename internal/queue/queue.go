package queue

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const idByteLength = 16

// Item represents a staged outbound file stored in queue.json.
type Item struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Path          string    `json:"path"`
	Size          int64     `json:"size"`
	MIMEType      string    `json:"mime_type"`
	AddedAt       time.Time `json:"added_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	DownloadCount int       `json:"download_count"`
}

// PublicItem is the safe JSON representation returned over HTTP APIs.
// It intentionally omits the local disk Path.
type PublicItem struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Size          int64     `json:"size"`
	MIMEType      string    `json:"mime_type"`
	AddedAt       time.Time `json:"added_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	DownloadCount int       `json:"download_count"`
	DownloadPath  string    `json:"download_path"`
	DownloadURL   string    `json:"download_url"`
}

// ToPublic converts an Item into a PublicItem without exposing local paths.
func (it Item) ToPublic(baseURL string) PublicItem {
	dlPath := "/api/download/" + it.ID
	return PublicItem{
		ID:            it.ID,
		Name:          it.Name,
		Size:          it.Size,
		MIMEType:      it.MIMEType,
		AddedAt:       it.AddedAt,
		ExpiresAt:     it.ExpiresAt,
		DownloadCount: it.DownloadCount,
		DownloadPath:  dlPath,
		DownloadURL:   baseURL + dlPath,
	}
}

// Queue manages outbound files served directly from their original paths.
type Queue struct {
	mu          sync.RWMutex
	storagePath string
	expiry      time.Duration
	items       map[string]*Item
	nowFunc     func() time.Time
}

// New initializes a Queue backed by storagePath (JSON file).
func New(storagePath string, expiry time.Duration) (*Queue, error) {
	if expiry <= 0 {
		expiry = 24 * time.Hour
	}
	q := &Queue{
		storagePath: storagePath,
		expiry:      expiry,
		items:       make(map[string]*Item),
		nowFunc:     time.Now,
	}
	if err := q.load(); err != nil {
		return nil, err
	}
	q.mu.Lock()
	changed := q.pruneLocked(q.nowFunc())
	if changed {
		_ = q.saveLocked()
	}
	q.mu.Unlock()
	return q, nil
}

// Add stages a regular file by its disk path without copying its contents.
func (q *Queue) Add(filePath string) (Item, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return Item{}, fmt.Errorf("resolve path: %w", err)
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return Item{}, fmt.Errorf("stat file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Item{}, fmt.Errorf("%q is not a regular file", absPath)
	}

	id, err := generateID()
	if err != nil {
		return Item{}, err
	}

	now := q.nowFunc().UTC()
	item := &Item{
		ID:            id,
		Name:          filepath.Base(absPath),
		Path:          filepath.Clean(absPath),
		Size:          info.Size(),
		MIMEType:      detectMIME(absPath),
		AddedAt:       now,
		ExpiresAt:     now.Add(q.expiry),
		DownloadCount: 0,
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	q.pruneLocked(now)
	q.items[item.ID] = item
	if err := q.saveLocked(); err != nil {
		return Item{}, err
	}
	return *item, nil
}

// List returns non-expired, still-existing items sorted newest-first.
func (q *Queue) List() []Item {
	q.mu.Lock()
	defer q.mu.Unlock()

	changed := q.pruneLocked(q.nowFunc().UTC())
	if changed {
		_ = q.saveLocked()
	}

	result := make([]Item, 0, len(q.items))
	for _, it := range q.items {
		result = append(result, *it)
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].AddedAt.Equal(result[j].AddedAt) {
			return result[i].AddedAt.After(result[j].AddedAt)
		}
		return result[i].ID < result[j].ID
	})
	return result
}

// Get fetches an item by strict hex ID if it exists, has not expired, and is still a regular file.
func (q *Queue) Get(id string) (Item, bool) {
	if !IsValidID(id) {
		return Item{}, false
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	it, ok := q.items[id]
	if !ok {
		return Item{}, false
	}
	now := q.nowFunc().UTC()
	if !it.ExpiresAt.After(now) {
		delete(q.items, id)
		_ = q.saveLocked()
		return Item{}, false
	}
	info, err := os.Stat(it.Path)
	if err != nil || !info.Mode().IsRegular() {
		delete(q.items, id)
		_ = q.saveLocked()
		return Item{}, false
	}
	// Refresh size in case file changed on disk.
	it.Size = info.Size()
	return *it, true
}

// IncrementDownloads bumps the download counter for id and persists queue state.
func (q *Queue) IncrementDownloads(id string) error {
	if !IsValidID(id) {
		return errors.New("invalid queue id")
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	it, ok := q.items[id]
	if !ok {
		return os.ErrNotExist
	}
	it.DownloadCount++
	return q.saveLocked()
}

// Remove deletes an item from the queue. It never deletes the underlying file on disk.
func (q *Queue) Remove(id string) bool {
	if !IsValidID(id) {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if _, ok := q.items[id]; !ok {
		return false
	}
	delete(q.items, id)
	_ = q.saveLocked()
	return true
}

// IsValidID reports whether id is a lowercase 32-character hex string.
func IsValidID(id string) bool {
	if len(id) != idByteLength*2 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isDigit := c >= '0' && c <= '9'
		isHex := c >= 'a' && c <= 'f'
		if !isDigit && !isHex {
			return false
		}
	}
	return true
}

func (q *Queue) pruneLocked(now time.Time) bool {
	changed := false
	for id, it := range q.items {
		if !it.ExpiresAt.After(now) {
			delete(q.items, id)
			changed = true
			continue
		}
		info, err := os.Stat(it.Path)
		if err != nil || !info.Mode().IsRegular() {
			delete(q.items, id)
			changed = true
		}
	}
	return changed
}

func (q *Queue) load() error {
	data, err := os.ReadFile(q.storagePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read queue: %w", err)
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if len(data) == 0 {
		return nil
	}
	var list []Item
	if err := json.Unmarshal(data, &list); err != nil {
		// Corrupted queue state should not prevent app startup.
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range list {
		it := list[i]
		if IsValidID(it.ID) {
			copied := it
			q.items[it.ID] = &copied
		}
	}
	return nil
}

func (q *Queue) saveLocked() error {
	if q.storagePath == "" {
		return nil
	}
	dir := filepath.Dir(q.storagePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create queue dir: %w", err)
	}

	list := make([]Item, 0, len(q.items))
	for _, it := range q.items {
		list = append(list, *it)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].AddedAt.After(list[j].AddedAt)
	})

	encoded, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal queue: %w", err)
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(dir, ".queue-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp queue: %w", err)
	}
	tmpName := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(encoded); err != nil {
		return fmt.Errorf("write temp queue: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("chmod temp queue: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp queue: %w", err)
	}
	if err := os.Rename(tmpName, q.storagePath); err != nil {
		return fmt.Errorf("replace queue: %w", err)
	}
	success = true
	return nil
}

func generateID() (string, error) {
	buf := make([]byte, idByteLength)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func detectMIME(filePath string) string {
	ext := filepath.Ext(filePath)
	if ext != "" {
		if mt := mime.TypeByExtension(ext); mt != "" {
			return mt
		}
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "application/octet-stream"
	}
	defer f.Close()

	var buf [512]byte
	n, _ := f.Read(buf[:])
	if n == 0 {
		return "application/octet-stream"
	}
	return http.DetectContentType(buf[:n])
}

//go:build !windows

package clipboard

import "sync"

// StubClipboard is an in-memory clipboard fallback for non-Windows builds.
type StubClipboard struct {
	mu   sync.RWMutex
	text string
}

// New returns a new stub clipboard handler.
func New() *StubClipboard {
	return &StubClipboard{}
}

func (c *StubClipboard) GetText() (string, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.text, nil
}

func (c *StubClipboard) SetText(text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.text = text
	return nil
}

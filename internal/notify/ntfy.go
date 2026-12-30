package notify

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const DefaultNtfyServer = "https://ntfy.sh"

// NtfyClient sends optional push notifications to an ntfy server.
type NtfyClient struct {
	Client *http.Client
}

// NewNtfyClient returns an NtfyClient with a 10-second timeout.
func NewNtfyClient() *NtfyClient {
	return &NtfyClient{
		Client: &http.Client{Timeout: 10 * time.Second},
	}
}

// SendFilePush notifies the configured ntfy topic with a direct download URL for a staged file.
func (c *NtfyClient) SendFilePush(serverURL, topic, token, deviceName, filename string, size int64, downloadURL, inboxURL string) error {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return nil
	}
	endpoint, err := buildTopicURL(serverURL, topic)
	if err != nil {
		return err
	}

	title := "LanDrop: " + sanitizeHeaderValue(filename)
	if dn := sanitizeHeaderValue(deviceName); dn != "" {
		title = fmt.Sprintf("LanDrop (%s): %s", dn, sanitizeHeaderValue(filename))
	}

	body := fmt.Sprintf("%s (%s) — tap to download over Wi-Fi", filename, humanBytes(size))
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("create ntfy request: %w", err)
	}
	req.Header.Set("Title", title)
	req.Header.Set("Tags", "inbox_tray")
	if downloadURL != "" {
		req.Header.Set("Click", downloadURL)
		actions := fmt.Sprintf("view, Download, %s", downloadURL)
		if inboxURL != "" {
			actions += fmt.Sprintf("; view, Open Inbox, %s", inboxURL)
		}
		req.Header.Set("Actions", actions)
	}
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}

	return c.do(req)
}

// SendClipboardPush notifies the configured ntfy topic about updated PC clipboard text.
func (c *NtfyClient) SendClipboardPush(serverURL, topic, token, deviceName, text, inboxURL string) error {
	topic = strings.TrimSpace(topic)
	if topic == "" {
		return nil
	}
	endpoint, err := buildTopicURL(serverURL, topic)
	if err != nil {
		return err
	}

	preview := strings.TrimSpace(text)
	if len([]rune(preview)) > 500 {
		preview = string([]rune(preview)[:497]) + "..."
	}
	if preview == "" {
		preview = "Clipboard updated on PC"
	}

	title := "LanDrop Clipboard"
	if dn := sanitizeHeaderValue(deviceName); dn != "" {
		title = fmt.Sprintf("LanDrop (%s) Clipboard", dn)
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(preview))
	if err != nil {
		return fmt.Errorf("create ntfy request: %w", err)
	}
	req.Header.Set("Title", title)
	req.Header.Set("Tags", "clipboard")
	if inboxURL != "" {
		req.Header.Set("Click", inboxURL)
	}
	if strings.TrimSpace(token) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	}

	return c.do(req)
}

func (c *NtfyClient) do(req *http.Request) error {
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send ntfy push: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ntfy server returned status %d", resp.StatusCode)
	}
	return nil
}

func buildTopicURL(serverURL, topic string) (string, error) {
	base := strings.TrimSpace(serverURL)
	if base == "" {
		base = DefaultNtfyServer
	}
	base = strings.TrimRight(base, "/")
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid ntfy server URL: %q", serverURL)
	}
	return base + "/" + url.PathEscape(topic), nil
}

func sanitizeHeaderValue(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func humanBytes(b int64) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	val := float64(b)
	for _, u := range units {
		val /= 1024
		if val < 1024 || u == units[len(units)-1] {
			return fmt.Sprintf("%.1f %s", val, u)
		}
	}
	return fmt.Sprintf("%d B", b)
}

//go:build windows

package notify

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

const (
	appUserModelID      = "LanDrop.App"
	createNoWindowFlags = 0x08000000
)

// WindowsNotifier displays native Windows toast notifications via WinRT PowerShell.
type WindowsNotifier struct{}

// New returns a new Windows toast notifier.
func New() *WindowsNotifier {
	return &WindowsNotifier{}
}

// EnsureAUMID registers the per-user AppUserModelID so Windows displays LanDrop toasts cleanly.
func EnsureAUMID() error {
	keyPath := `Software\Classes\AppUserModelId\` + appUserModelID
	k, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("register AUMID: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue("DisplayName", "LanDrop"); err != nil {
		return fmt.Errorf("set AUMID DisplayName: %w", err)
	}
	return nil
}

// NotifyFileReceived displays a toast notification for incoming files from iPhone.
func (n *WindowsNotifier) NotifyFileReceived(names []string, openTarget string) {
	if len(names) == 0 {
		return
	}
	var msg string
	if len(names) == 1 {
		msg = fmt.Sprintf("Saved %s", names[0])
	} else {
		msg = fmt.Sprintf("Saved %d files (%s, ...)", len(names), names[0])
	}
	launchURI := toLaunchURI(openTarget)
	ShowToast("LanDrop — File Received", msg, launchURI)
}

// NotifyClipboardUpdated displays a toast notification when clipboard text is received.
func (n *WindowsNotifier) NotifyClipboardUpdated(preview, launchURL string) {
	msg := strings.TrimSpace(preview)
	msg = strings.ReplaceAll(msg, "\r\n", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	if len([]rune(msg)) > 120 {
		msg = string([]rune(msg)[:117]) + "..."
	}
	if msg == "" {
		msg = "Clipboard updated from iPhone"
	}
	ShowToast("LanDrop — Clipboard Updated", msg, launchURL)
}

// NotifyFilesQueued displays a toast notification when files are queued for iPhone.
func (n *WindowsNotifier) NotifyFilesQueued(count int, firstName string) {
	if count <= 0 {
		return
	}
	var msg string
	if count == 1 {
		msg = fmt.Sprintf("Ready for iPhone: %s", firstName)
	} else {
		msg = fmt.Sprintf("Ready for iPhone: %d files (%s, ...)", count, firstName)
	}
	ShowToast("LanDrop — Queued for iPhone", msg, "")
}

// ShowToast displays a native Windows toast notification asynchronously.
func ShowToast(title, message, launchURI string) {
	go func() {
		xmlTitle := escapeXML(title)
		xmlMsg := escapeXML(message)
		launchAttr := ""
		if strings.TrimSpace(launchURI) != "" {
			launchAttr = fmt.Sprintf(` activationType="protocol" launch="%s"`, escapeXML(launchURI))
		}

		toastXML := fmt.Sprintf(
			`<toast%s><visual><binding template="ToastGeneric"><text>%s</text><text>%s</text></binding></visual></toast>`,
			launchAttr, xmlTitle, xmlMsg,
		)

		script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] > $null
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$xml.LoadXml(@'
%s
'@)
$toast = New-Object Windows.UI.Notifications.ToastNotification $xml
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('%s').Show($toast)`,
			toastXML, appUserModelID,
		)

		encoded := encodePowerShellUTF16Base64(script)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		cmd := exec.CommandContext(ctx, "powershell.exe",
			"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-EncodedCommand", encoded,
		)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: createNoWindowFlags,
		}
		_ = cmd.Run()
	}()
}

// PathToFileURI converts a Windows filesystem path to a percent-encoded file:/// URI.
func PathToFileURI(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	slash := filepath.ToSlash(abs)
	parts := strings.Split(slash, "/")
	for i, part := range parts {
		if i == 0 && len(part) == 2 && part[1] == ':' {
			// Keep drive letter like "C:" unescaped.
			continue
		}
		parts[i] = url.PathEscape(part)
	}
	joined := strings.Join(parts, "/")
	if !strings.HasPrefix(joined, "/") {
		joined = "/" + joined
	}
	return "file://" + joined
}

func toLaunchURI(target string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		return ""
	}
	lower := strings.ToLower(t)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "file://") {
		return t
	}
	return PathToFileURI(t)
}

func escapeXML(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

func encodePowerShellUTF16Base64(script string) string {
	u16 := utf16.Encode([]rune(script))
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

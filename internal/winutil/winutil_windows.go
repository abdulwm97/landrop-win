//go:build windows

package winutil

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	swShowNormal        = 1
	ofnAllowMultiSelect = 0x00000200
	ofnExplorer         = 0x00080000
	ofnFileMustExist    = 0x00001000
	ofnNoChangeDir      = 0x00000008
	createNoWindowFlags = 0x08000000

	sendToShortcutName = "LanDrop (iPhone).lnk"
	runRegistryPath    = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName       = "LanDrop"
)

var (
	shell32            = windows.NewLazySystemDLL("shell32.dll")
	comdlg32           = windows.NewLazySystemDLL("comdlg32.dll")
	procShellExecuteW  = shell32.NewProc("ShellExecuteW")
	procGetOpenFileNmW = comdlg32.NewProc("GetOpenFileNameW")
)

type openFileNameW struct {
	lStructSize       uint32
	hwndOwner         uintptr
	hInstance         uintptr
	lpstrFilter       *uint16
	lpstrCustomFilter *uint16
	nMaxCustFilter    uint32
	nFilterIndex      uint32
	lpstrFile         *uint16
	nMaxFile          uint32
	lpstrFileTitle    *uint16
	nMaxFileTitle     uint32
	lpstrInitialDir   *uint16
	lpstrTitle        *uint16
	flags             uint32
	nFileOffset       uint16
	nFileExtension    uint16
	lpstrDefExt       *uint16
	lCustData         uintptr
	lpfnHook          uintptr
	lpTemplateName    *uint16
	pvReserved        uintptr
	dwReserved        uint32
	flagsEx           uint32
}

// OpenPathOrURL opens a file, folder, or HTTP(S) URL with the default Windows handler.
func OpenPathOrURL(target string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		0,
		swShowNormal,
	)
	if r <= 32 {
		return fmt.Errorf("ShellExecuteW failed (code %d): %w", r, callErr)
	}
	return nil
}

// PickFiles opens a native Windows multi-file picker dialog and returns selected absolute paths.
func PickFiles() ([]string, error) {
	const bufLen = 65536
	buf := make([]uint16, bufLen)

	filterStr := "All Files (*.*)\x00*.*\x00\x00"
	filterUTF16 := utf16.Encode([]rune(filterStr))
	titlePtr, _ := windows.UTF16PtrFromString("Select file(s) to send to iPhone")

	ofn := openFileNameW{
		lStructSize: uint32(unsafe.Sizeof(openFileNameW{})),
		lpstrFilter: &filterUTF16[0],
		lpstrFile:   &buf[0],
		nMaxFile:    bufLen,
		lpstrTitle:  titlePtr,
		flags:       ofnAllowMultiSelect | ofnExplorer | ofnFileMustExist | ofnNoChangeDir,
	}

	r, _, _ := procGetOpenFileNmW.Call(uintptr(unsafe.Pointer(&ofn)))
	if r == 0 {
		// User cancelled or closed dialog.
		return nil, nil
	}

	return parseMultiSelectBuffer(buf), nil
}

func parseMultiSelectBuffer(buf []uint16) []string {
	var parts []string
	start := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] == 0 {
			if i == start {
				break
			}
			parts = append(parts, string(utf16.Decode(buf[start:i])))
			start = i + 1
		}
	}
	if len(parts) == 0 {
		return nil
	}
	if len(parts) == 1 {
		return parts
	}
	dir := parts[0]
	out := make([]string, 0, len(parts)-1)
	for _, name := range parts[1:] {
		out = append(out, filepath.Join(dir, name))
	}
	return out
}

// SendToShortcutPath returns %APPDATA%\Microsoft\Windows\SendTo\LanDrop (iPhone).lnk.
func SendToShortcutPath() (string, error) {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		cfgDir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		appData = cfgDir
	}
	return filepath.Join(appData, "Microsoft", "Windows", "SendTo", sendToShortcutName), nil
}

// IsSendToInstalled reports whether the Explorer "Send To" shortcut exists.
func IsSendToInstalled() bool {
	p, err := SendToShortcutPath()
	if err != nil {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// InstallSendTo creates the Windows Explorer "Send To" shortcut pointing at exePath --send.
func InstallSendTo(exePath string) error {
	shortcutPath, err := SendToShortcutPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(shortcutPath), 0o755); err != nil {
		return fmt.Errorf("create SendTo dir: %w", err)
	}

	absExe, err := filepath.Abs(exePath)
	if err != nil {
		absExe = exePath
	}
	workDir := filepath.Dir(absExe)

	ps := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$ws = New-Object -ComObject WScript.Shell
$lnk = $ws.CreateShortcut('%s')
$lnk.TargetPath = '%s'
$lnk.Arguments = '--send'
$lnk.WorkingDirectory = '%s'
$lnk.IconLocation = '%s,0'
$lnk.Description = 'Send file(s) to iPhone via LanDrop'
$lnk.Save()`,
		escapePSString(shortcutPath),
		escapePSString(absExe),
		escapePSString(workDir),
		escapePSString(absExe),
	)

	encoded := encodePSBase64(ps)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-EncodedCommand", encoded,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindowFlags,
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("create SendTo shortcut: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// RemoveSendTo removes the Windows Explorer "Send To" shortcut if present.
func RemoveSendTo() error {
	shortcutPath, err := SendToShortcutPath()
	if err != nil {
		return err
	}
	if err := os.Remove(shortcutPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove SendTo shortcut: %w", err)
	}
	return nil
}

// IsAutoStartEnabled reports whether LanDrop is registered to start at Windows login.
func IsAutoStartEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runRegistryPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetStringValue(runValueName)
	return err == nil && strings.TrimSpace(val) != ""
}

// SetAutoStart enables or disables launching LanDrop at Windows login via HKCU Run key.
func SetAutoStart(enabled bool, exePath string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runRegistryPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open Run key: %w", err)
	}
	defer k.Close()

	if !enabled {
		if err := k.DeleteValue(runValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("delete Run value: %w", err)
		}
		return nil
	}

	absExe, err := filepath.Abs(exePath)
	if err != nil {
		absExe = exePath
	}
	if err := k.SetStringValue(runValueName, fmt.Sprintf(`"%s"`, absExe)); err != nil {
		return fmt.Errorf("set Run value: %w", err)
	}
	return nil
}

func escapePSString(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func encodePSBase64(script string) string {
	u16 := utf16.Encode([]rune(script))
	buf := make([]byte, len(u16)*2)
	for i, v := range u16 {
		buf[i*2] = byte(v)
		buf[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

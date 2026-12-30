//go:build windows

package winutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	swHide                = 0
	swShowNormal          = 1
	seeMaskNoCloseProcess = 0x00000040
	ofnAllowMultiSelect   = 0x00000200
	ofnExplorer           = 0x00080000
	ofnFileMustExist      = 0x00001000
	ofnNoChangeDir        = 0x00000008
	createNoWindowFlags   = 0x08000000

	sendToShortcutName = "LanDrop (iPhone).lnk"
	contextMenuKeyPath = `Software\Classes\*\shell\LanDrop`
	contextMenuCmdPath = `Software\Classes\*\shell\LanDrop\command`
	firewallRuleName   = "LanDrop (TCP-In)"
	runRegistryPath    = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName       = "LanDrop"

	mbYesNo         = 0x00000004
	mbIconQuestion  = 0x00000020
	mbSetForeground = 0x00010000
	mbTopmost       = 0x00040000
	idYes           = 6
)

// FirewallStatus summarizes whether LanDrop's Private inbound rule is active and the current Windows network profile.
type FirewallStatus struct {
	RuleEnabled     bool   `json:"rule_enabled"`
	NetworkCategory string `json:"network_category"`
}

var (
	shell32            = windows.NewLazySystemDLL("shell32.dll")
	comdlg32           = windows.NewLazySystemDLL("comdlg32.dll")
	user32             = windows.NewLazySystemDLL("user32.dll")
	procShellExecuteW  = shell32.NewProc("ShellExecuteW")
	procShellExecuteEx = shell32.NewProc("ShellExecuteExW")
	procSHChangeNotify = shell32.NewProc("SHChangeNotify")
	procGetOpenFileNmW = comdlg32.NewProc("GetOpenFileNameW")
	procMessageBoxW    = user32.NewProc("MessageBoxW")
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

// shellExecuteInfoW matches the exact 64-bit Windows SHELLEXECUTEINFOW layout.
type shellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	hIconOrMonitor uintptr
	hProcess       uintptr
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

// InstallSendTo creates the Windows Explorer "Send To" shortcut pointing at exePath --send using pure-Go COM.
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
	return createShortcutCOM(
		shortcutPath,
		absExe,
		"--send",
		filepath.Dir(absExe),
		absExe,
		"Send file(s) to iPhone via LanDrop",
	)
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

// IsContextMenuInstalled reports whether the direct Explorer right-click entry is registered for the current user.
func IsContextMenuInstalled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, contextMenuCmdPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	val, _, err := k.GetStringValue("")
	return err == nil && strings.TrimSpace(val) != ""
}

// InstallContextMenu registers "Send to iPhone (LanDrop)" directly in HKCU\Software\Classes\*\shell\LanDrop (no admin required).
func InstallContextMenu(exePath string) error {
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		absExe = exePath
	}

	rootKey, _, err := registry.CreateKey(registry.CURRENT_USER, contextMenuKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create context menu key: %w", err)
	}
	defer rootKey.Close()
	if err := rootKey.SetStringValue("", "Send to iPhone (LanDrop)"); err != nil {
		return fmt.Errorf("set context menu label: %w", err)
	}
	if err := rootKey.SetStringValue("Icon", fmt.Sprintf(`"%s",0`, absExe)); err != nil {
		return fmt.Errorf("set context menu icon: %w", err)
	}

	cmdKey, _, err := registry.CreateKey(registry.CURRENT_USER, contextMenuCmdPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create context menu command key: %w", err)
	}
	defer cmdKey.Close()
	if err := cmdKey.SetStringValue("", fmt.Sprintf(`"%s" --send "%%1"`, absExe)); err != nil {
		return fmt.Errorf("set context menu command: %w", err)
	}
	notifyShellChange()
	return nil
}

// RemoveContextMenu removes the direct Explorer right-click entry if present.
func RemoveContextMenu() error {
	if err := registry.DeleteKey(registry.CURRENT_USER, contextMenuCmdPath); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("delete context menu command key: %w", err)
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, contextMenuKeyPath); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("delete context menu key: %w", err)
	}
	notifyShellChange()
	return nil
}

func notifyShellChange() {
	// SHCNE_ASSOCCHANGED (0x08000000), SHCNF_IDLIST (0)
	_, _, _ = procSHChangeNotify.Call(0x08000000, 0, 0, 0)
}

// IsExplorerIntegrationInstalled reports whether both the direct Explorer right-click menu and Send To shortcut are installed.
func IsExplorerIntegrationInstalled() bool {
	return IsContextMenuInstalled() && IsSendToInstalled()
}

// InstallExplorerIntegration installs both the direct Explorer right-click entry and the Send To shortcut.
func InstallExplorerIntegration(exePath string) error {
	if err := InstallContextMenu(exePath); err != nil {
		return err
	}
	if err := InstallSendTo(exePath); err != nil {
		return err
	}
	return nil
}

// RemoveExplorerIntegration removes both the direct Explorer right-click entry and the Send To shortcut.
func RemoveExplorerIntegration() error {
	ctxErr := RemoveContextMenu()
	sendErr := RemoveSendTo()
	if ctxErr != nil {
		return ctxErr
	}
	return sendErr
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
	if err := k.SetStringValue(runValueName, fmt.Sprintf(`"%s" --no-browser`, absExe)); err != nil {
		return fmt.Errorf("set Run value: %w", err)
	}
	return nil
}

// CheckFirewallStatus inspects the active Windows network profile and LanDrop's Private TCP inbound rule via netsh.exe.
func CheckFirewallStatus(port int) FirewallStatus {
	status := FirewallStatus{NetworkCategory: "Unknown"}
	if port < 1 || port > 65535 {
		return status
	}

	if out, err := runNetsh("advfirewall", "show", "currentprofile"); err == nil {
		status.NetworkCategory = parseNetshProfileOutput(out)
	}
	if out, err := runNetsh("advfirewall", "firewall", "show", "rule", "name="+firewallRuleName); err == nil {
		status.RuleEnabled = parseNetshRuleOutput(out, port)
	}
	return status
}

func runNetsh(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "netsh.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindowFlags,
	}
	out, err := cmd.Output()
	return string(out), err
}

func parseNetshProfileOutput(output string) string {
	hasPrivate := false
	hasDomain := false
	hasPublic := false

	for _, line := range strings.Split(output, "\n") {
		lower := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(lower, "private profile settings") {
			hasPrivate = true
		} else if strings.HasPrefix(lower, "domain profile settings") {
			hasDomain = true
		} else if strings.HasPrefix(lower, "public profile settings") {
			hasPublic = true
		}
	}

	switch {
	case hasPrivate:
		return "Private"
	case hasDomain:
		return "DomainAuthenticated"
	case hasPublic:
		return "Public"
	default:
		return "Unknown"
	}
}

func parseNetshRuleOutput(output string, port int) bool {
	portStr := strconv.Itoa(port)
	var enabled, inbound, hasPrivate, isTCP, portMatch, allowAction bool

	checkAndReset := func() bool {
		return enabled && inbound && hasPrivate && isTCP && portMatch && allowAction
	}

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "rule name:") {
			if checkAndReset() {
				return true
			}
			enabled, inbound, hasPrivate, isTCP, portMatch, allowAction = false, false, false, false, false, false
			continue
		}
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:idx]))
		val := strings.TrimSpace(line[idx+1:])
		lowerVal := strings.ToLower(val)

		switch key {
		case "enabled":
			enabled = lowerVal == "yes"
		case "direction":
			inbound = lowerVal == "in"
		case "profiles":
			for _, part := range strings.Split(lowerVal, ",") {
				if strings.TrimSpace(part) == "private" {
					hasPrivate = true
					break
				}
			}
		case "protocol":
			isTCP = lowerVal == "tcp"
		case "localport":
			for _, part := range strings.Split(val, ",") {
				if strings.TrimSpace(part) == portStr {
					portMatch = true
					break
				}
			}
		case "action":
			allowAction = lowerVal == "allow"
		}
	}

	return checkAndReset()
}

// ConfirmDialog shows a native topmost Windows Yes/No dialog and returns true if the user clicks Yes.
func ConfirmDialog(title, message string) bool {
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return false
	}
	msgPtr, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return false
	}
	flags := uintptr(mbYesNo | mbIconQuestion | mbSetForeground | mbTopmost)
	r, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(msgPtr)), uintptr(unsafe.Pointer(titlePtr)), flags)
	return r == idYes
}

// ApplyFirewallLocal applies the Private firewall rule (and optionally switches Public networks to Private).
// Intended to be called inside an elevated `landrop.exe --apply-firewall` process.
func ApplyFirewallLocal(port int, switchPublicToPrivate bool) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	if switchPublicToPrivate {
		if err := switchPublicNetworksToPrivateCOM(); err != nil {
			// Best effort: continue to configure the firewall rule even if COM call fails.
			_ = err
		}
	}

	// Remove any existing rule with the same name (ignore error when not found).
	_, _ = runNetsh("advfirewall", "firewall", "delete", "rule", "name="+firewallRuleName)

	out, err := runNetsh(
		"advfirewall", "firewall", "add", "rule",
		"name="+firewallRuleName,
		"dir=in",
		"action=allow",
		"protocol=TCP",
		fmt.Sprintf("localport=%d", port),
		"profile=private",
		"enable=yes",
		"description=Allows LAN transfers between this PC and iPhone on Private networks only.",
	)
	if err != nil {
		return fmt.Errorf("netsh add rule failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

// ConfigureFirewallPrivate elevates the current LanDrop executable once via UAC (ShellExecuteExW "runas")
// to run `--apply-firewall` directly without spawning PowerShell.
func ConfigureFirewallPrivate(port int, switchPublicToPrivate bool) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}

	args := fmt.Sprintf("--apply-firewall --port %d", port)
	if switchPublicToPrivate {
		args += " --switch-private"
	}

	verbPtr, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(args)
	if err != nil {
		return err
	}

	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swHide,
	}

	r, _, _ := procShellExecuteEx.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 || sei.hProcess == 0 {
		return errors.New("administrator permission was cancelled or firewall update failed")
	}
	hProc := windows.Handle(sei.hProcess)
	defer windows.CloseHandle(hProc)

	waitRes, err := windows.WaitForSingleObject(hProc, 60000)
	if err != nil || waitRes != windows.WAIT_OBJECT_0 {
		return errors.New("timed out waiting for firewall update")
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(hProc, &exitCode); err != nil || exitCode != 0 {
		return errors.New("administrator permission was cancelled or firewall update failed")
	}
	return nil
}

// OpenNetworkSettings opens the Windows Network & Internet settings page.
func OpenNetworkSettings() error {
	return OpenPathOrURL("ms-settings:network")
}

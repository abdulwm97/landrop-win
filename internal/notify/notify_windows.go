//go:build windows

package notify

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmApp            = 0x8000
	wmNotifyCallback = wmApp + 1
	wmShowToast      = wmApp + 2
	wmDestroy        = 0x0002

	nimAdd    = 0x00000000
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo = 0x00000001

	ninBalloonHide      = 0x0403
	ninBalloonTimeout   = 0x0404
	ninBalloonUserClick = 0x0405

	idiApplication = 32512
	swShowNormal   = 1
	notifyIconID   = 1
)

var (
	user32                = windows.NewLazySystemDLL("user32.dll")
	shell32               = windows.NewLazySystemDLL("shell32.dll")
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procRegisterClassExW  = user32.NewProc("RegisterClassExW")
	procCreateWindowExW   = user32.NewProc("CreateWindowExW")
	procDefWindowProcW    = user32.NewProc("DefWindowProcW")
	procGetMessageW       = user32.NewProc("GetMessageW")
	procTranslateMessage  = user32.NewProc("TranslateMessage")
	procDispatchMessageW  = user32.NewProc("DispatchMessageW")
	procPostMessageW      = user32.NewProc("PostMessageW")
	procLoadIconW         = user32.NewProc("LoadIconW")
	procShellNotifyIconW  = shell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW     = shell32.NewProc("ShellExecuteW")
	procGetModuleHandleW  = kernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type point struct {
	x int32
	y int32
}

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

// notifyIconDataW matches the exact 64-bit Windows NOTIFYICONDATAW (V4) layout.
type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

type pendingToast struct {
	title        string
	message      string
	launchTarget string
}

var (
	notifyOnce  sync.Once
	readyOnce   sync.Once
	notifyReady = make(chan struct{})
	notifyHwnd  uintptr
	notifyIcon  uintptr
	toastMu     sync.Mutex
	nextToast   *pendingToast
	activeToast *pendingToast
)

func signalNotifyReady() {
	readyOnce.Do(func() {
		close(notifyReady)
	})
}

// WindowsNotifier displays native Windows notifications via Shell_NotifyIconW (NIF_INFO) with zero subprocesses.
type WindowsNotifier struct{}

// New returns a new Windows toast notifier.
func New() *WindowsNotifier {
	return &WindowsNotifier{}
}

// EnsureAUMID is retained for compatibility; native Shell_NotifyIconW notifications need no registry setup.
func EnsureAUMID() error {
	return nil
}

// NotifyFileReceived displays a toast notification for incoming files from iPhone.
func (n *WindowsNotifier) NotifyFileReceived(names []string, openTarget string) {
	if len(names) == 0 {
		return
	}
	var message string
	if len(names) == 1 {
		message = fmt.Sprintf("Saved %s", names[0])
	} else {
		message = fmt.Sprintf("Saved %d files (%s, ...)", len(names), names[0])
	}
	ShowToast("LanDrop — File Received", message, strings.TrimSpace(openTarget))
}

// NotifyClipboardUpdated displays a toast notification when clipboard text is received.
func (n *WindowsNotifier) NotifyClipboardUpdated(preview, launchURL string) {
	message := strings.TrimSpace(preview)
	message = strings.ReplaceAll(message, "\r\n", " ")
	message = strings.ReplaceAll(message, "\n", " ")
	if len([]rune(message)) > 120 {
		message = string([]rune(message)[:117]) + "..."
	}
	if message == "" {
		message = "Clipboard updated from iPhone"
	}
	ShowToast("LanDrop — Clipboard Updated", message, strings.TrimSpace(launchURL))
}

// NotifyFilesQueued displays a toast notification when files are queued for iPhone.
func (n *WindowsNotifier) NotifyFilesQueued(count int, firstName string) {
	if count <= 0 {
		return
	}
	var message string
	if count == 1 {
		message = fmt.Sprintf("Ready for iPhone: %s", firstName)
	} else {
		message = fmt.Sprintf("Ready for iPhone: %d files (%s, ...)", count, firstName)
	}
	ShowToast("LanDrop — Queued for iPhone", message, "")
}

// ShowToast displays a native Windows notification asynchronously using Shell_NotifyIconW.
func ShowToast(title, message, launchTarget string) {
	ensureNotifyWindow()
	if notifyHwnd == 0 {
		return
	}
	toastMu.Lock()
	nextToast = &pendingToast{
		title:        title,
		message:      message,
		launchTarget: strings.TrimSpace(launchTarget),
	}
	toastMu.Unlock()
	_, _, _ = procPostMessageW.Call(notifyHwnd, wmShowToast, 0, 0)
}

func ensureNotifyWindow() {
	notifyOnce.Do(func() {
		go runNotifyLoop()
		<-notifyReady
	})
}

func runNotifyLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer signalNotifyReady()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, err := windows.UTF16PtrFromString("LanDropNotifyWndClass")
	if err != nil {
		return
	}
	wndTitle, _ := windows.UTF16PtrFromString("LanDropNotify")
	hIcon, _, _ := procLoadIconW.Call(hInst, 1)
	if hIcon == 0 {
		hIcon, _, _ = procLoadIconW.Call(0, uintptr(idiApplication))
	}
	notifyIcon = hIcon

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(notifyWndProc),
		hInstance:     hInst,
		lpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(wndTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	notifyHwnd = hwnd
	if hwnd == 0 {
		return
	}

	// Signal ready before entering message loop.
	signalNotifyReady()

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func notifyWndProc(hwnd uintptr, uMsg uint32, wParam, lParam uintptr) uintptr {
	switch uMsg {
	case wmShowToast:
		toastMu.Lock()
		pt := nextToast
		nextToast = nil
		activeToast = pt
		toastMu.Unlock()
		if pt != nil {
			showBalloon(hwnd, pt.title, pt.message)
		}
		return 0
	case wmNotifyCallback:
		event := uint32(lParam & 0xFFFF)
		switch event {
		case ninBalloonUserClick:
			toastMu.Lock()
			var target string
			if activeToast != nil {
				target = activeToast.launchTarget
				activeToast = nil
			}
			toastMu.Unlock()
			deleteBalloonIcon(hwnd)
			if target != "" {
				go openTarget(target)
			}
		case ninBalloonTimeout, ninBalloonHide:
			toastMu.Lock()
			activeToast = nil
			toastMu.Unlock()
			deleteBalloonIcon(hwnd)
		}
		return 0
	case wmDestroy:
		deleteBalloonIcon(hwnd)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(uMsg), wParam, lParam)
	return ret
}

func showBalloon(hwnd uintptr, title, message string) {
	deleteBalloonIcon(hwnd)

	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              notifyIconID,
		uFlags:           nifMessage | nifIcon | nifTip | nifInfo,
		uCallbackMessage: wmNotifyCallback,
		hIcon:            notifyIcon,
		dwInfoFlags:      niifInfo,
	}
	copyUTF16(nid.szTip[:], "LanDrop")
	copyUTF16(nid.szInfoTitle[:], title)
	copyUTF16(nid.szInfo[:], message)

	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func deleteBalloonIcon(hwnd uintptr) {
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   hwnd,
		uID:    notifyIconID,
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func copyUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	encoded := utf16.Encode([]rune(s))
	if len(encoded) >= len(dst) {
		encoded = encoded[:len(dst)-1]
	}
	copy(dst, encoded)
	dst[len(encoded)] = 0
}

func openTarget(target string) {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return
	}
	filePtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return
	}
	_, _, _ = procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		0,
		swShowNormal,
	)
}

//go:build windows

package winutil

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	clsctxInprocServer    = 0x1
	coinitApartmentThread = 0x2
	rpcEChangedMode       = 0x80010106
	nlmEnumConnected      = 1
	nlmCategoryPublic     = 0
	nlmCategoryPrivate    = 1
)

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")

	clsidShellLink = windows.GUID{
		Data1: 0x00021401,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIShellLinkW = windows.GUID{
		Data1: 0x000214F9,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIPersistFile = windows.GUID{
		Data1: 0x0000010B,
		Data2: 0x0000,
		Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	clsidNetworkListManager = windows.GUID{
		Data1: 0xDCB00C01,
		Data2: 0x570F,
		Data3: 0x4A9B,
		Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B},
	}
	iidINetworkListManager = windows.GUID{
		Data1: 0xDCB00000,
		Data2: 0x570F,
		Data3: 0x4A9B,
		Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B},
	}
)

type comObject struct {
	vtbl *[32]uintptr
}

func comCall(obj *comObject, index int, args ...uintptr) uintptr {
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(unsafe.Pointer(obj)))
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(obj.vtbl[index], all...)
	return r
}

func comRelease(obj *comObject) {
	if obj != nil {
		_ = comCall(obj, 2) // IUnknown::Release
	}
}

func hresultFailed(hr uintptr) bool {
	return int32(hr) < 0
}

func coInit() (func(), error) {
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThread)
	// S_OK (0), S_FALSE (1), or RPC_E_CHANGED_MODE are all usable.
	if int32(hr) < 0 && uint32(hr) != rpcEChangedMode {
		return nil, fmt.Errorf("CoInitializeEx failed: 0x%08x", uint32(hr))
	}
	if uint32(hr) == rpcEChangedMode {
		return func() {}, nil
	}
	return func() {
		_, _, _ = procCoUninitialize.Call()
	}, nil
}

// createShortcutCOM creates a Windows .lnk shortcut using pure-Go COM (IShellLinkW + IPersistFile).
func createShortcutCOM(shortcutPath, targetPath, args, workDir, iconLoc, description string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	uninit, err := coInit()
	if err != nil {
		return err
	}
	defer uninit()

	var shellLink *comObject
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidShellLink)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIShellLinkW)),
		uintptr(unsafe.Pointer(&shellLink)),
	)
	if hresultFailed(hr) || shellLink == nil {
		return fmt.Errorf("CoCreateInstance(ShellLink) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(shellLink)

	targetPtr, err := windows.UTF16PtrFromString(targetPath)
	if err != nil {
		return err
	}
	argsPtr, err := windows.UTF16PtrFromString(args)
	if err != nil {
		return err
	}
	workPtr, err := windows.UTF16PtrFromString(workDir)
	if err != nil {
		return err
	}
	iconPtr, err := windows.UTF16PtrFromString(iconLoc)
	if err != nil {
		return err
	}
	descPtr, err := windows.UTF16PtrFromString(description)
	if err != nil {
		return err
	}
	lnkPtr, err := windows.UTF16PtrFromString(shortcutPath)
	if err != nil {
		return err
	}

	// IShellLinkW vtable: SetDescription(7), SetWorkingDirectory(9), SetArguments(11), SetIconLocation(17), SetPath(20).
	if hr := comCall(shellLink, 20, uintptr(unsafe.Pointer(targetPtr))); hresultFailed(hr) {
		return fmt.Errorf("IShellLinkW::SetPath failed: 0x%08x", uint32(hr))
	}
	if hr := comCall(shellLink, 11, uintptr(unsafe.Pointer(argsPtr))); hresultFailed(hr) {
		return fmt.Errorf("IShellLinkW::SetArguments failed: 0x%08x", uint32(hr))
	}
	if hr := comCall(shellLink, 9, uintptr(unsafe.Pointer(workPtr))); hresultFailed(hr) {
		return fmt.Errorf("IShellLinkW::SetWorkingDirectory failed: 0x%08x", uint32(hr))
	}
	if hr := comCall(shellLink, 17, uintptr(unsafe.Pointer(iconPtr)), 0); hresultFailed(hr) {
		return fmt.Errorf("IShellLinkW::SetIconLocation failed: 0x%08x", uint32(hr))
	}
	if hr := comCall(shellLink, 7, uintptr(unsafe.Pointer(descPtr))); hresultFailed(hr) {
		return fmt.Errorf("IShellLinkW::SetDescription failed: 0x%08x", uint32(hr))
	}

	// QueryInterface(0) for IPersistFile.
	var persistFile *comObject
	if hr := comCall(shellLink, 0, uintptr(unsafe.Pointer(&iidIPersistFile)), uintptr(unsafe.Pointer(&persistFile))); hresultFailed(hr) || persistFile == nil {
		return fmt.Errorf("QueryInterface(IPersistFile) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(persistFile)

	// IPersistFile::Save(6) with fRemember = TRUE (1).
	if hr := comCall(persistFile, 6, uintptr(unsafe.Pointer(lnkPtr)), 1); hresultFailed(hr) {
		return fmt.Errorf("IPersistFile::Save failed: 0x%08x", uint32(hr))
	}
	return nil
}

// switchPublicNetworksToPrivateCOM switches connected Public Windows networks to Private via INetworkListManager COM.
func switchPublicNetworksToPrivateCOM() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	uninit, err := coInit()
	if err != nil {
		return err
	}
	defer uninit()

	var nlm *comObject
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidNetworkListManager)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidINetworkListManager)),
		uintptr(unsafe.Pointer(&nlm)),
	)
	if hresultFailed(hr) || nlm == nil {
		return fmt.Errorf("CoCreateInstance(NetworkListManager) failed: 0x%08x", uint32(hr))
	}
	defer comRelease(nlm)

	// INetworkListManager::GetNetworks(7)
	var enumNet *comObject
	if hr := comCall(nlm, 7, uintptr(nlmEnumConnected), uintptr(unsafe.Pointer(&enumNet))); hresultFailed(hr) || enumNet == nil {
		return fmt.Errorf("INetworkListManager::GetNetworks failed: 0x%08x", uint32(hr))
	}
	defer comRelease(enumNet)

	for {
		var netObj *comObject
		var fetched uint32
		// IEnumNetworks::Next(8)
		hr := comCall(enumNet, 8, 1, uintptr(unsafe.Pointer(&netObj)), uintptr(unsafe.Pointer(&fetched)))
		if hresultFailed(hr) || fetched == 0 || netObj == nil {
			break
		}
		var category int32
		// INetwork::GetCategory(18)
		if ghr := comCall(netObj, 18, uintptr(unsafe.Pointer(&category))); !hresultFailed(ghr) && category == nlmCategoryPublic {
			// INetwork::SetCategory(19)
			_ = comCall(netObj, 19, uintptr(nlmCategoryPrivate))
		}
		comRelease(netObj)
	}
	return nil
}

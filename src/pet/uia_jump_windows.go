//go:build windows

package main

import (
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	modOleAut32          = syscall.NewLazyDLL("oleaut32.dll")
	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")
	procVariantClear     = modOleAut32.NewProc("VariantClear")
	procSysStringLen     = modOleAut32.NewProc("SysStringLen")

	clsidCUIAutomation = comGUID{0xFF48DBA4, 0x60EF, 0x4201, [8]byte{0xAA, 0x87, 0x54, 0x10, 0x3E, 0xEF, 0x59, 0x4E}}
	iidIUIAutomation   = comGUID{0x30CBE57D, 0xD9D0, 0x452A, [8]byte{0xAB, 0x13, 0x7A, 0xC5, 0xAC, 0x48, 0x25, 0xEE}}
)

// comVariant matches the 24-byte Windows x64 VARIANT layout.
type comVariant struct {
	VT        uint16
	Reserved1 uint16
	Reserved2 uint16
	Reserved3 uint16
	Val       uint64
	Pad       uint64
}

func uiaVariantToString(v *comVariant) string {
	const vtBSTR = 8
	if v == nil || v.VT != vtBSTR || v.Val == 0 {
		return ""
	}
	bstr := uintptr(v.Val)
	n, _, _ := procSysStringLen.Call(bstr)
	if n == 0 || n > 4096 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(ptrFromUintptr(bstr)), n))
}

func uiaURLMatchesSuffix(rawURL, wantSuffix string) bool {
	u := strings.ToLower(strings.TrimSpace(rawURL))
	s := strings.ToLower(strings.TrimSpace(wantSuffix))
	if u == "" || s == "" {
		return false
	}
	idx := strings.Index(u, s)
	if idx < 0 {
		return false
	}
	end := idx + len(s)
	if end == len(u) {
		return true
	}
	next := u[end]
	return next == '?' || next == '#' || next == '/'
}

func uiaLinkNameMatchesTitle(linkName, targetTitle string) bool {
	name := strings.ToLower(strings.TrimSpace(linkName))
	raw := strings.TrimSpace(targetTitle)
	want := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(raw, "…"), "...")))
	if name == "" || want == "" {
		return false
	}
	if name == want {
		return true
	}
	if (strings.HasSuffix(raw, "…") || strings.HasSuffix(raw, "...")) &&
		len([]rune(want)) >= 8 && strings.HasPrefix(name, want) {
		return true
	}
	return false
}

// invokeConversationLinkUIA uses pure-Go Windows UI Automation (COM) to locate the target
// conversation hyperlink in Antigravity's accessibility tree (preferring exact /c/<convID>
// URL matching, falling back to /c/ hyperlink Name matching) and invoke it directly.
// Zero keystrokes, zero clipboard mutation, zero Ctrl+K flicker, ~30-60ms total.
func invokeConversationLinkUIA(hwnd uintptr, convID, title string) bool {
	if hwnd == 0 {
		return false
	}
	wantSuffix := ""
	if cid := strings.TrimSpace(convID); cid != "" && cid != "_default" {
		wantSuffix = "/c/" + strings.ToLower(cid)
	}
	if wantSuffix == "" && strings.TrimSpace(title) == "" {
		return false
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const (
		clsctxInprocServer   = 0x1
		treeScopeDescendants = 4
		propControlType      = 30003
		propName             = 30005
		propValueValue       = 30045
		ctrlHyperlink        = 50005
		patternInvoke        = 10000
		vtI4                 = 3
		hrRPCChangedMode     = 0x80010106
	)

	hr, _, _ := procCoInitializeEx.Call(0, coInitMultithreaded)
	if hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	} else if uint32(hr) != hrRPCChangedMode {
		return false
	}

	var uia uintptr
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidCUIAutomation)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIUIAutomation)),
		uintptr(unsafe.Pointer(&uia)),
	)
	if hr != 0 || uia == 0 {
		return false
	}
	defer comRelease(uia)

	var root uintptr
	hr, _, _ = syscall.SyscallN(comVTable(uia)[6], uia, hwnd, uintptr(unsafe.Pointer(&root))) // ElementFromHandle
	if hr != 0 || root == 0 {
		return false
	}
	defer comRelease(root)

	vCtrl := comVariant{VT: vtI4, Val: ctrlHyperlink}
	var cond uintptr
	hr, _, _ = syscall.SyscallN(comVTable(uia)[23], uia, propControlType, uintptr(unsafe.Pointer(&vCtrl)), uintptr(unsafe.Pointer(&cond))) // CreatePropertyCondition
	if hr != 0 || cond == 0 {
		return false
	}
	defer comRelease(cond)

	var arr uintptr
	hr, _, _ = syscall.SyscallN(comVTable(root)[6], root, treeScopeDescendants, cond, uintptr(unsafe.Pointer(&arr))) // FindAll
	if hr != 0 || arr == 0 {
		return false
	}
	defer comRelease(arr)

	var count int32
	hr, _, _ = syscall.SyscallN(comVTable(arr)[3], arr, uintptr(unsafe.Pointer(&count))) // get_Length
	if hr != 0 || count <= 0 {
		return false
	}

	var targetElem uintptr
	var titleFallback uintptr
	defer func() {
		if titleFallback != 0 {
			comRelease(titleFallback)
		}
	}()

	for i := int32(0); i < count; i++ {
		var el uintptr
		hr, _, _ = syscall.SyscallN(comVTable(arr)[4], arr, uintptr(i), uintptr(unsafe.Pointer(&el))) // GetElement
		if hr != 0 || el == 0 {
			continue
		}

		var vVal comVariant
		urlStr := ""
		if hrVal, _, _ := syscall.SyscallN(comVTable(el)[10], el, propValueValue, uintptr(unsafe.Pointer(&vVal))); hrVal == 0 {
			urlStr = uiaVariantToString(&vVal)
			procVariantClear.Call(uintptr(unsafe.Pointer(&vVal)))
		}

		if wantSuffix != "" && uiaURLMatchesSuffix(urlStr, wantSuffix) {
			targetElem = el
			break
		}

		if titleFallback == 0 && strings.TrimSpace(title) != "" && strings.Contains(strings.ToLower(urlStr), "/c/") {
			var vName comVariant
			nameStr := ""
			if hrName, _, _ := syscall.SyscallN(comVTable(el)[10], el, propName, uintptr(unsafe.Pointer(&vName))); hrName == 0 {
				nameStr = uiaVariantToString(&vName)
				procVariantClear.Call(uintptr(unsafe.Pointer(&vName)))
			}
			if uiaLinkNameMatchesTitle(nameStr, title) {
				titleFallback = el
				continue
			}
		}

		comRelease(el)
	}

	if targetElem == 0 && titleFallback != 0 {
		targetElem = titleFallback
		titleFallback = 0
	}
	if targetElem == 0 {
		return false
	}
	defer comRelease(targetElem)

	var invokePat uintptr
	hr, _, _ = syscall.SyscallN(comVTable(targetElem)[16], targetElem, patternInvoke, uintptr(unsafe.Pointer(&invokePat))) // GetCurrentPattern
	if hr != 0 || invokePat == 0 {
		return false
	}
	defer comRelease(invokePat)

	hr, _, _ = syscall.SyscallN(comVTable(invokePat)[3], invokePat) // Invoke
	return hr == 0
}

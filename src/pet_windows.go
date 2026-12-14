//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	modPetUser32       = syscall.NewLazyDLL("user32.dll")
	modPetShell32      = syscall.NewLazyDLL("shell32.dll")
	procPetFindWindowW = modPetUser32.NewProc("FindWindowW")
	procPetShowWindow  = modPetUser32.NewProc("ShowWindow")
	procShellExecuteW  = modPetShell32.NewProc("ShellExecuteW")
)

const (
	petSwShowNA             = 8
	petSwShowNormal         = 1
	createBreakawayFromJob  = 0x01000000
	createNewProcessGroup   = 0x00000200
	petNativeWindowClassStr = "IrisNativeDesktopPetClass"
)

// PetWindow launches and tracks the standalone native Win32 desktop pet binary (bin/iris-pet.exe),
// detached from the MCP server's Job Object so Antigravity plugin reloads never terminate the pet.
// PetWindow 负责拉起独立纯 Go 原生透明桌宠进程（bin/iris-pet.exe），并脱离父进程 Job Object 避免 MCP 热重载误杀桌宠。
type PetWindow struct {
	mu         sync.Mutex
	pluginRoot string
	dataDir    string
	pinned     bool
}

// NewPetWindow constructs a detached desktop pet launcher.
// NewPetWindow 构造独立脱离式桌宠进程管理器。
func NewPetWindow(pluginRoot, dataDir string) *PetWindow {
	return &PetWindow{
		pluginRoot: pluginRoot,
		dataDir:    dataDir,
		pinned:     true,
	}
}

func findExistingPetHWND() uintptr {
	cls, err := syscall.UTF16PtrFromString(petNativeWindowClassStr)
	if err != nil {
		return 0
	}
	hwnd, _, _ := procPetFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	return hwnd
}

func quoteWinArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
}

// Open launches or focuses bin/iris-pet.exe pointed at the running loopback companion server.
// Open 启动或唤醒指向当前本地回环服务的 bin/iris-pet.exe 透明桌宠。
func (p *PetWindow) Open(origin string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if hwnd := findExistingPetHWND(); hwnd != 0 {
		procPetShowWindow.Call(hwnd, petSwShowNA)
		return nil
	}

	petExe := filepath.Join(p.pluginRoot, "bin", "iris-pet.exe")
	if _, err := os.Stat(petExe); err != nil {
		return fmt.Errorf("iris-pet.exe not found at %s: %w", petExe, err)
	}

	args := []string{
		"--plugin_root=" + p.pluginRoot,
		"--data_dir=" + p.dataDir,
		"--companion_url=" + origin,
	}

	// Primary: ShellExecuteW launches iris-pet.exe via the Windows Shell cleanly detached from any
	// parent MCP Job Object (KILL_ON_JOB_CLOSE).
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quoteWinArg(a)
	}
	verbPtr, _ := syscall.UTF16PtrFromString("open")
	exePtr, _ := syscall.UTF16PtrFromString(petExe)
	paramPtr, _ := syscall.UTF16PtrFromString(strings.Join(quoted, " "))
	dirPtr, _ := syscall.UTF16PtrFromString(p.pluginRoot)
	ret, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(paramPtr)),
		uintptr(unsafe.Pointer(dirPtr)),
		petSwShowNormal,
	)
	if ret > 32 {
		return nil
	}

	// Fallback: exec.Command with CREATE_BREAKAWAY_FROM_JOB | CREATE_NEW_PROCESS_GROUP.
	cmd := exec.Command(petExe, args...)
	cmd.Dir = p.pluginRoot
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createBreakawayFromJob | createNewProcessGroup,
	}
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
		return nil
	}

	cmd2 := exec.Command(petExe, args...)
	cmd2.Dir = p.pluginRoot
	cmd2.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewProcessGroup,
	}
	if err := cmd2.Start(); err != nil {
		return fmt.Errorf("launch iris-pet.exe: %w", err)
	}
	_ = cmd2.Process.Release()
	return nil
}

func (p *PetWindow) StartDrag() bool                       { return false }
func (p *PetWindow) SetSize(_ string) (int32, int32, bool) { return 225, 400, false }
func (p *PetWindow) TogglePin() bool                       { return p.pinned }
func (p *PetWindow) Pinned() bool                          { return p.pinned }

// Close is an intentional no-op: reloading iris-companion.exe must NEVER kill the user's live desktop pet;
// iris-pet.exe automatically reconnects to the restarted server via server.json.
// Close 刻意保留为空操作：MCP 伴随服务热重载时绝不误杀用户桌宠，桌宠会通过 server.json 自动重连。
func (p *PetWindow) Close() {}

//go:build windows

package main

import (
	"encoding/json"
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

// petLaunchConfig persists the active plugin paths and loopback server origin under
// %LOCALAPPDATA%\GeminiIris\launch.json so iris-pet.exe can be spawned with zero CLI arguments
// via Windows Explorer delegation (completely outside Antigravity's MCP Job Object).
type petLaunchConfig struct {
	PluginRoot   string `json:"pluginRoot"`
	DataDir      string `json:"dataDir"`
	CompanionURL string `json:"companionUrl"`
}

func petLaunchConfigPath() string {
	base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if base == "" {
		base, _ = os.UserCacheDir()
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "GeminiIris", "launch.json")
}

func writePetLaunchConfig(dst string, cfg petLaunchConfig) error {
	if dst == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// PetWindow launches and tracks the standalone native Win32 desktop pet binary (bin/iris-pet.exe),
// delegated through Windows Explorer so the pet lives under desktop explorer.exe completely
// outside the MCP server's Job Object and survives every plugin hot-reload.
// PetWindow 通过 Windows Explorer 桌面壳托管拉起独立的 bin/iris-pet.exe，使其彻底脱离 MCP 进程组，热重载插件时永不掉线。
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

	petExe := filepath.Clean(filepath.Join(p.pluginRoot, "bin", "iris-pet.exe"))
	if _, err := os.Stat(petExe); err != nil {
		return fmt.Errorf("iris-pet.exe not found at %s: %w", petExe, err)
	}

	_ = writePetLaunchConfig(petLaunchConfigPath(), petLaunchConfig{
		PluginRoot:   filepath.Clean(p.pluginRoot),
		DataDir:      filepath.Clean(p.dataDir),
		CompanionURL: origin,
	})

	// Primary: delegate launch to the persistent Windows desktop explorer.exe shell.
	// Unlike ShellExecuteW("open", exe) which runs CreateProcessW in-process and inherits
	// Antigravity's KILL_ON_JOB_CLOSE Job Object, invoking `explorer.exe <exe>` forwards via
	// Shell IPC to desktop explorer.exe, spawning iris-pet.exe completely outside the MCP Job!
	expCmd := exec.Command("explorer.exe", petExe)
	expCmd.Dir = p.pluginRoot
	expCmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := expCmd.Start(); err == nil {
		go func() {
			_ = expCmd.Wait()
		}()
		return nil
	}

	// Fallback 1: exec.Command with CREATE_BREAKAWAY_FROM_JOB | CREATE_NEW_PROCESS_GROUP.
	args := []string{
		"--plugin_root=" + p.pluginRoot,
		"--data_dir=" + p.dataDir,
		"--companion_url=" + origin,
	}
	cmd := exec.Command(petExe, args...)
	cmd.Dir = p.pluginRoot
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createBreakawayFromJob | createNewProcessGroup,
	}
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
		return nil
	}

	// Fallback 2: ShellExecuteW.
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

	// Fallback 3: direct launch.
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

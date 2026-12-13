//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// PetWindow launches and tracks the standalone Wails v3 frameless transparent desktop pet binary.
// PetWindow 负责拉起并管理独立的 Wails v3 无边框透明桌宠进程（bin/iris-pet.exe）。
type PetWindow struct {
	mu         sync.Mutex
	pluginRoot string
	dataDir    string
	cmd        *exec.Cmd
	pinned     bool
}

// NewPetWindow constructs a Wails v3 desktop pet process manager.
// NewPetWindow 构造 Wails v3 透明桌宠进程管理器。
func NewPetWindow(pluginRoot, dataDir string) *PetWindow {
	return &PetWindow{
		pluginRoot: pluginRoot,
		dataDir:    dataDir,
		pinned:     true,
	}
}

// Open launches bin/iris-pet.exe pointed at the running loopback companion server.
// Open 启动指向当前本地回环服务的 bin/iris-pet.exe 透明桌宠。
func (p *PetWindow) Open(origin string) error {
	p.mu.Lock()
	if p.cmd != nil && p.cmd.Process != nil && p.cmd.ProcessState == nil {
		p.mu.Unlock()
		return nil
	}
	petExe := filepath.Join(p.pluginRoot, "bin", "iris-pet.exe")
	if _, err := os.Stat(petExe); err != nil {
		p.mu.Unlock()
		return fmt.Errorf("iris-pet.exe not found at %s: %w", petExe, err)
	}
	cmd := exec.Command(petExe,
		"--plugin_root="+p.pluginRoot,
		"--data_dir="+p.dataDir,
		"--companion_url="+origin,
	)
	if err := cmd.Start(); err != nil {
		p.mu.Unlock()
		return fmt.Errorf("launch iris-pet.exe: %w", err)
	}
	p.cmd = cmd
	p.mu.Unlock()

	go func() {
		_ = cmd.Wait()
		p.mu.Lock()
		if p.cmd == cmd {
			p.cmd = nil
		}
		p.mu.Unlock()
	}()
	return nil
}

func (p *PetWindow) StartDrag() bool                       { return false }
func (p *PetWindow) SetSize(_ string) (int32, int32, bool) { return 225, 400, false }
func (p *PetWindow) TogglePin() bool                       { return p.pinned }
func (p *PetWindow) Pinned() bool                          { return p.pinned }

// Close terminates the running Wails v3 pet process if owned by this server.
// Close 关闭当前由服务端拉起的 Wails v3 桌宠进程。
func (p *PetWindow) Close() {
	p.mu.Lock()
	cmd := p.cmd
	p.cmd = nil
	p.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

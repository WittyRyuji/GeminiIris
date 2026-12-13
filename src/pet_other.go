//go:build !windows

package main

import "fmt"

// PetWindow is a cross-platform stub on non-Windows hosts.
// PetWindow 为非 Windows 平台的占位实现。
type PetWindow struct{}

func NewPetWindow(_, _ string) *PetWindow      { return &PetWindow{} }
func (p *PetWindow) Open(_ string) error       { return fmt.Errorf("floating desktop pet is only supported on Windows") }
func (p *PetWindow) StartDrag() bool           { return false }
func (p *PetWindow) SetSize(_ string) (int32, int32, bool) { return 230, 408, false }
func (p *PetWindow) TogglePin() bool           { return false }
func (p *PetWindow) Pinned() bool              { return false }
func (p *PetWindow) Close()                    {}

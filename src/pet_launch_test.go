//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWritePetLaunchConfigAtomicRoundtrip(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "GeminiIris", "launch.json")
	want := petLaunchConfig{
		PluginRoot:   `C:\Users\Ryuji\.gemini\config\plugins\iris-companion`,
		DataDir:      `C:\Users\Ryuji\.gemini\antigravity\plugin_data\iris-companion`,
		CompanionURL: "http://127.0.0.1:47921",
	}
	if err := writePetLaunchConfig(dst, want); err != nil {
		t.Fatalf("writePetLaunchConfig failed: %v", err)
	}
	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("read back launch.json: %v", err)
	}
	var got petLaunchConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal launch.json: %v", err)
	}
	if got != want {
		t.Fatalf("roundtrip mismatch: got %+v, want %+v", got, want)
	}
}

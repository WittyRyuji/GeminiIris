//go:build windows

package main

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"
)

var procPlaySoundW = modWinmm.NewProc("PlaySoundW")

const (
	sndSync      = 0x0000
	sndAsync     = 0x0001
	sndNoDefault = 0x0002
	sndMemory    = 0x0004
)

// AudioPlayer plays studio Mandarin & German whisper WAV cues using native winmm.dll PlaySoundW
// with in-memory PCM gain scaling and instant cancellation (~0.1 MB RAM, zero external deps).
type AudioPlayer struct {
	mu             sync.Mutex
	audioDir       string
	activeBuf      []byte // kept alive while SND_MEMORY|SND_ASYNC plays
	cancelCh       chan struct{}
	lastCuedState  string
	lastIdleSighAt time.Time
}

func newAudioPlayer(pluginRoot string) *AudioPlayer {
	return &AudioPlayer{
		audioDir: filepath.Join(pluginRoot, "assets", "audio"),
	}
}

func (a *AudioPlayer) Stop() {
	a.mu.Lock()
	if a.cancelCh != nil {
		close(a.cancelCh)
		a.cancelCh = nil
	}
	procPlaySoundW.Call(0, 0, 0)
	a.activeBuf = nil
	a.mu.Unlock()
}

func (a *AudioPlayer) ResetCuedState() {
	a.mu.Lock()
	a.lastCuedState = ""
	a.mu.Unlock()
}

func (a *AudioPlayer) HandleState(state string, enabled bool) {
	if !enabled {
		a.Stop()
		return
	}
	if state == "working" {
		a.ResetCuedState()
		a.Stop()
		return
	}
	if state == "idle" {
		a.ResetCuedState()
		a.mu.Lock()
		due := time.Since(a.lastIdleSighAt) > 10*time.Minute
		if due {
			a.lastIdleSighAt = time.Now()
		}
		a.mu.Unlock()
		if due {
			go a.playSequence([]cueStep{{key: "de_idle_sigh", gain: 0.50}})
		}
		return
	}

	a.mu.Lock()
	if (state == "asking" || state == "error") && a.lastCuedState == state {
		a.mu.Unlock()
		return
	}
	a.lastCuedState = state
	a.mu.Unlock()

	steps := []cueStep{
		{key: "zh_v2_" + state, gain: 0.95},
		{key: "de_" + state, gain: 0.58, delayBefore: 220 * time.Millisecond},
	}
	go a.playSequence(steps)
}

type cueStep struct {
	key         string
	gain        float64
	delayBefore time.Duration
}

func (a *AudioPlayer) playSequence(steps []cueStep) {
	a.mu.Lock()
	if a.cancelCh != nil {
		close(a.cancelCh)
	}
	ch := make(chan struct{})
	a.cancelCh = ch
	procPlaySoundW.Call(0, 0, 0)
	a.activeBuf = nil
	a.mu.Unlock()

	for _, st := range steps {
		if st.delayBefore > 0 {
			select {
			case <-ch:
				return
			case <-time.After(st.delayBefore):
			}
		}
		wavPath := filepath.Join(a.audioDir, st.key+".wav")
		raw, err := os.ReadFile(wavPath)
		if err != nil || len(raw) < 44 {
			continue
		}
		scaled, dur := scaleWAV16(raw, 0.85*st.gain)

		a.mu.Lock()
		select {
		case <-ch:
			a.mu.Unlock()
			return
		default:
		}
		a.activeBuf = scaled
		procPlaySoundW.Call(uintptr(unsafe.Pointer(&a.activeBuf[0])), 0, sndMemory|sndAsync|sndNoDefault)
		a.mu.Unlock()

		if dur <= 0 {
			dur = 1200 * time.Millisecond
		}
		select {
		case <-ch:
			return
		case <-time.After(dur):
		}
	}
}

// scaleWAV16 scales 16-bit PCM samples in a RIFF/WAVE byte slice and returns (buf, duration).
func scaleWAV16(raw []byte, gain float64) ([]byte, time.Duration) {
	if len(raw) < 44 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return raw, 0
	}
	buf := append([]byte(nil), raw...)
	if gain < 0 {
		gain = 0
	}
	if gain > 1.0 {
		gain = 1.0
	}

	var (
		audioFormat uint16
		bitsPerSamp uint16
		byteRate    uint32
		dataOff     int
		dataSize    int
	)
	pos := 12
	for pos+8 <= len(buf) {
		id := string(buf[pos : pos+4])
		sz := int(binary.LittleEndian.Uint32(buf[pos+4 : pos+8]))
		body := pos + 8
		if body+sz > len(buf) {
			sz = len(buf) - body
		}
		if id == "fmt " && sz >= 16 {
			audioFormat = binary.LittleEndian.Uint16(buf[body : body+2])
			byteRate = binary.LittleEndian.Uint32(buf[body+8 : body+12])
			bitsPerSamp = binary.LittleEndian.Uint16(buf[body+14 : body+16])
		} else if id == "data" {
			dataOff = body
			dataSize = sz
		}
		pos = body + sz
		if sz%2 == 1 {
			pos++
		}
	}

	var dur time.Duration
	if byteRate > 0 && dataSize > 0 {
		dur = time.Duration(float64(dataSize) / float64(byteRate) * float64(time.Second))
	}
	if audioFormat == 1 && bitsPerSamp == 16 && dataOff > 0 && dataSize >= 2 && math.Abs(gain-1.0) > 0.01 {
		end := dataOff + dataSize
		if end > len(buf) {
			end = len(buf)
		}
		for i := dataOff; i+1 < end; i += 2 {
			s := int16(binary.LittleEndian.Uint16(buf[i : i+2]))
			v := int32(math.Round(float64(s) * gain))
			if v > 32767 {
				v = 32767
			} else if v < -32768 {
				v = -32768
			}
			binary.LittleEndian.PutUint16(buf[i:i+2], uint16(int16(v)))
		}
	}
	return buf, dur
}

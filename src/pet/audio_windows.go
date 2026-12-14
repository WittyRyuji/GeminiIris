//go:build windows

package main

import (
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
// with in-memory perceptual PCM volume scaling, dynamic multi-clip non-repeating shuffle pools,
// and instant cancellation (~0.1 MB RAM, zero external deps).
type AudioPlayer struct {
	mu             sync.Mutex
	audioDir       string
	activeBuf      []byte // kept alive while SND_MEMORY|SND_ASYNC plays
	cancelCh       chan struct{}
	lastCuedState  string
	lastIdleSighAt time.Time
	lastPickKey    map[string]string // prefix -> last played clip key (prevents immediate repeats)
	rng            *rand.Rand
}

func newAudioPlayer(pluginRoot string) *AudioPlayer {
	return &AudioPlayer{
		audioDir:       filepath.Join(pluginRoot, "assets", "audio"),
		lastIdleSighAt: time.Now(),
		lastPickKey:    make(map[string]string),
		rng:            rand.New(rand.NewSource(time.Now().UnixNano())),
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

// volumeToGain converts 0..100 UI slider volume into a smooth perceptual amplitude gain (0..1).
func volumeToGain(volume int) float64 {
	if volume <= 0 {
		return 0
	}
	if volume >= 100 {
		return 1.0
	}
	v := float64(volume) / 100.0
	return math.Pow(v, 1.35)
}

// listPoolKeys discovers all WAV clip keys matching exact "<base>.wav" or "<base>_*.wav"
// (e.g. zh_v2_done.wav, zh_v2_done_2.wav ... zh_v2_done_5.wav) in sorted deterministic order.
func (a *AudioPlayer) listPoolKeys(base string) []string {
	entries, err := os.ReadDir(a.audioDir)
	if err != nil {
		return nil
	}
	wantExact := strings.ToLower(base + ".wav")
	wantPref := strings.ToLower(base + "_")
	var keys []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		low := strings.ToLower(name)
		if !strings.HasSuffix(low, ".wav") {
			continue
		}
		if low == wantExact || strings.HasPrefix(low, wantPref) {
			keys = append(keys, strings.TrimSuffix(name, filepath.Ext(name)))
		}
	}
	sort.Strings(keys)
	return keys
}

// pickVariantKeyLocked picks a clip key from "<base>" pool without repeating the immediately previous clip.
func (a *AudioPlayer) pickVariantKeyLocked(base string) string {
	keys := a.listPoolKeys(base)
	if len(keys) == 0 {
		return base
	}
	if len(keys) == 1 {
		a.lastPickKey[base] = keys[0]
		return keys[0]
	}
	prev := a.lastPickKey[base]
	cands := make([]string, 0, len(keys))
	for _, k := range keys {
		if k != prev {
			cands = append(cands, k)
		}
	}
	if len(cands) == 0 {
		cands = keys
	}
	chosen := cands[a.rng.Intn(len(cands))]
	a.lastPickKey[base] = chosen
	return chosen
}

// HandleState triggers state voice cues at the configured 0..100 volume, returning the selected
// Mandarin & German clip keys so UI speech bubbles can match the exact spoken variation.
func (a *AudioPlayer) HandleState(state string, volume int, playGerman bool) (zhKey, deKey string) {
	masterGain := volumeToGain(volume)
	if masterGain <= 0.001 {
		a.Stop()
		return "", ""
	}
	if state == "working" {
		a.ResetCuedState()
		a.Stop()
		return "", ""
	}
	if state == "idle" {
		a.ResetCuedState()
		a.mu.Lock()
		due := time.Since(a.lastIdleSighAt) >= 10*time.Minute
		var sighKey string
		if due {
			a.lastIdleSighAt = time.Now()
			sighKey = a.pickVariantKeyLocked("de_idle_sigh")
		}
		a.mu.Unlock()
		if due && sighKey != "" {
			go a.playSequence([]cueStep{{key: sighKey, gain: masterGain * 0.55}})
		}
		return "", ""
	}

	a.mu.Lock()
	if (state == "asking" || state == "error") && a.lastCuedState == state {
		a.mu.Unlock()
		return "", ""
	}
	a.lastCuedState = state
	a.lastIdleSighAt = time.Now()
	zhKey = a.pickVariantKeyLocked("zh_v2_" + state)
	if playGerman {
		deKey = a.pickVariantKeyLocked("de_" + state)
	}
	a.mu.Unlock()

	steps := []cueStep{
		{key: zhKey, gain: masterGain},
	}
	if playGerman && deKey != "" {
		steps = append(steps, cueStep{key: deKey, gain: masterGain * 0.62, delayBefore: 220 * time.Millisecond})
	}
	go a.playSequence(steps)
	return zhKey, deKey
}

// PlayBackgroundCue plays a one-shot audio cue for a background conversation completion/error
// without disturbing active state deduplication.
func (a *AudioPlayer) PlayBackgroundCue(state string, volume int, playGerman bool) (zhKey, deKey string) {
	masterGain := volumeToGain(volume)
	if masterGain <= 0.001 {
		return "", ""
	}
	if state != "done" && state != "error" && state != "asking" {
		return "", ""
	}
	a.mu.Lock()
	a.lastIdleSighAt = time.Now()
	zhKey = a.pickVariantKeyLocked("zh_v2_" + state)
	if playGerman {
		deKey = a.pickVariantKeyLocked("de_" + state)
	}
	a.mu.Unlock()

	steps := []cueStep{
		{key: zhKey, gain: masterGain * 0.88},
	}
	if playGerman && deKey != "" {
		steps = append(steps, cueStep{key: deKey, gain: masterGain * 0.56, delayBefore: 220 * time.Millisecond})
	}
	go a.playSequence(steps)
	return zhKey, deKey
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
		scaled, dur := scaleWAV16(raw, st.gain)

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

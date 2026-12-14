//go:build windows

package main

import (
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"runtime/debug"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	modOle32             = syscall.NewLazyDLL("ole32.dll")
	modMFPlat            = syscall.NewLazyDLL("mfplat.dll")
	modMFReadWrite       = syscall.NewLazyDLL("mfreadwrite.dll")
	procCoInitializeEx   = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize   = modOle32.NewProc("CoUninitialize")
	procMFStartup        = modMFPlat.NewProc("MFStartup")
	procMFShutdown       = modMFPlat.NewProc("MFShutdown")
	procMFCreateAttrs    = modMFPlat.NewProc("MFCreateAttributes")
	procMFCreateMediaTyp = modMFPlat.NewProc("MFCreateMediaType")
	procMFCreateReader   = modMFReadWrite.NewProc("MFCreateSourceReaderFromURL")
)

type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	guidMFEnableVideoProc  = comGUID{0xFB394F3D, 0xCCF1, 0x42EE, [8]byte{0xBB, 0xB3, 0x32, 0xB0, 0x3C, 0x53, 0x21, 0xD1}}
	guidMFLowLatency       = comGUID{0x9C27891A, 0xED7A, 0x40E1, [8]byte{0x88, 0xE8, 0xB2, 0x27, 0x27, 0xA0, 0x24, 0xEE}}
	guidMFMTMajorType      = comGUID{0x48EBA18E, 0xF8C9, 0x4687, [8]byte{0xBF, 0x11, 0x0A, 0x74, 0xC9, 0xF9, 0x6A, 0x8F}}
	guidMFMTSubtype        = comGUID{0xF7E34C9A, 0x42E8, 0x4714, [8]byte{0xB7, 0x4B, 0xCB, 0x29, 0xD7, 0x2C, 0x35, 0xE5}}
	guidMFMTFrameSize      = comGUID{0x1652C33D, 0xD6B2, 0x4012, [8]byte{0xB8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xA3, 0x7D}}
	guidMFMTFrameRate      = comGUID{0xC459A2E8, 0x3D2C, 0x4E44, [8]byte{0xB1, 0x32, 0xFE, 0xE5, 0x15, 0x6C, 0x7B, 0xB0}}
	guidMFMTDefaultStride  = comGUID{0x644B4E48, 0x1E02, 0x4516, [8]byte{0xB0, 0xEB, 0xC0, 0x1C, 0xA9, 0xD4, 0x9A, 0xC6}}
	guidMFMediaTypeVideo   = comGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
	guidMFVideoFormatRGB32       = comGUID{0x00000016, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
	guidMFVideoFormatNV12        = comGUID{0x3231564E, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
	iidICodecAPI                 = comGUID{0x901DB4C7, 0x31CE, 0x41A2, [8]byte{0x85, 0xDC, 0x8F, 0xA0, 0xBF, 0x41, 0xB8, 0xDA}}
	guidAVDecNumWorkerThreads    = comGUID{0x9561C3E8, 0xEA9E, 0x4435, [8]byte{0x9B, 0x1E, 0xA9, 0x3E, 0x69, 0x18, 0x94, 0xD8}}
	guidNull                     = comGUID{}
)

const (
	coInitMultithreaded    = 0x0
	mfVersion              = 0x00020070
	mfStartupFull          = 0x0
	mfFirstVideoStream     = 0xFFFFFFFC
	mfReaderFlagEndOfStrm  = 0x00000002
	mfReaderFlagStreamTick = 0x00000100
)

// variantUI4 represents a Windows VARIANT with VT_UI4 (uint32) for ICodecAPI::SetValue.
type variantUI4 struct {
	vt        uint16
	reserved1 uint16
	reserved2 uint16
	reserved3 uint16
	val       uint32
	pad1      uint32
	pad2      uint64
}

// propVariantI8 represents a Windows PROPVARIANT with VT_I8 (int64) for SetCurrentPosition.
type propVariantI8 struct {
	vt        uint16
	reserved1 uint16
	reserved2 uint16
	reserved3 uint16
	val       int64
	pad       uint64
}

var (
	mfInitOnce sync.Once
	mfInitErr  error
)

func ensureMFStartup() error {
	mfInitOnce.Do(func() {
		procCoInitializeEx.Call(0, coInitMultithreaded)
		hr, _, _ := procMFStartup.Call(mfVersion, mfStartupFull)
		if int32(hr) < 0 {
			mfInitErr = fmt.Errorf("MFStartup failed: 0x%08X", uint32(hr))
		}
	})
	return mfInitErr
}

func ptrFromUintptr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func comVTable(obj uintptr) *[64]uintptr {
	return *(**[64]uintptr)(ptrFromUintptr(obj))
}

func comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	vt := comVTable(obj)
	syscall.SyscallN(vt[2], obj)
}

// VideoFrame holds one decoded video frame (NV12 or RGBA) ready for chroma-key rendering.
// VideoFrame 保存一帧已解码的视频图像（NV12 或 RGBA），供实时抠像渲染器零分配复用。
type VideoFrame struct {
	Width  int
	Height int
	Stride int
	IsNV12 bool
	Data   []byte
}

// MFVideoReader decodes an H.264 MP4 clip via native Windows Media Foundation into NV12 frames
// using zero CGO and minimal memory.
type MFVideoReader struct {
	reader uintptr
	width  int
	height int
	stride int
	fps    float64
	isNV12 bool
	buf    []byte
	eof    bool
}

func openMFVideoReader(path string) (*MFVideoReader, error) {
	if err := ensureMFStartup(); err != nil {
		return nil, err
	}

	var attrs uintptr
	hr, _, _ := procMFCreateAttrs.Call(uintptr(unsafe.Pointer(&attrs)), 2)
	if int32(hr) < 0 {
		return nil, fmt.Errorf("MFCreateAttributes: 0x%08X", uint32(hr))
	}
	defer comRelease(attrs)

	// Enable low-latency decoding to minimize Media Foundation internal frame buffer pool memory.
	vtAttrs := comVTable(attrs)
	syscall.SyscallN(vtAttrs[21], attrs, uintptr(unsafe.Pointer(&guidMFLowLatency)), 1)

	u16Path, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var reader uintptr
	hr, _, _ = procMFCreateReader.Call(uintptr(unsafe.Pointer(u16Path)), attrs, uintptr(unsafe.Pointer(&reader)))
	if int32(hr) < 0 {
		return nil, fmt.Errorf("MFCreateSourceReaderFromURL(%s): 0x%08X", path, uint32(hr))
	}

	var outType uintptr
	hr, _, _ = procMFCreateMediaTyp.Call(uintptr(unsafe.Pointer(&outType)))
	if int32(hr) < 0 {
		comRelease(reader)
		return nil, fmt.Errorf("MFCreateMediaType: 0x%08X", uint32(hr))
	}
	vtType := comVTable(outType)
	syscall.SyscallN(vtType[24], outType, uintptr(unsafe.Pointer(&guidMFMTMajorType)), uintptr(unsafe.Pointer(&guidMFMediaTypeVideo)))
	// Request native H.264 NV12 first (zero color-converter MFT overhead, ~1.0 ms/frame).
	syscall.SyscallN(vtType[24], outType, uintptr(unsafe.Pointer(&guidMFMTSubtype)), uintptr(unsafe.Pointer(&guidMFVideoFormatNV12)))

	vtReader := comVTable(reader)
	hrNV, _, _ := syscall.SyscallN(vtReader[7], reader, uintptr(uint32(mfFirstVideoStream)), 0, outType)
	isNV12 := true
	if int32(hrNV) < 0 {
		syscall.SyscallN(vtType[24], outType, uintptr(unsafe.Pointer(&guidMFMTSubtype)), uintptr(unsafe.Pointer(&guidMFVideoFormatRGB32)))
		hrRGB, _, _ := syscall.SyscallN(vtReader[7], reader, uintptr(uint32(mfFirstVideoStream)), 0, outType)
		if int32(hrRGB) < 0 {
			comRelease(outType)
			comRelease(reader)
			return nil, fmt.Errorf("SetCurrentMediaType NV12=0x%08X RGB32=0x%08X", uint32(hrNV), uint32(hrRGB))
		}
		isNV12 = false
	}
	comRelease(outType)

	// Cap Media Foundation H.264 decoder worker threads to 2 (prevents spawning 30+ threads & ~30 MB
	// extra decode buffers on high-core CPUs while still decoding 720p at >200 FPS).
	var codecAPI uintptr
	hrSvc, _, _ := syscall.SyscallN(
		vtReader[11], // IMFSourceReader::GetServiceForStream
		reader,
		uintptr(uint32(mfFirstVideoStream)),
		uintptr(unsafe.Pointer(&guidNull)),
		uintptr(unsafe.Pointer(&iidICodecAPI)),
		uintptr(unsafe.Pointer(&codecAPI)),
	)
	if int32(hrSvc) >= 0 && codecAPI != 0 {
		vtCodec := comVTable(codecAPI)
		v2 := variantUI4{vt: 19, val: 2} // VT_UI4 = 19
		syscall.SyscallN(vtCodec[9], codecAPI, uintptr(unsafe.Pointer(&guidAVDecNumWorkerThreads)), uintptr(unsafe.Pointer(&v2)))
		comRelease(codecAPI)
	}

	var curType uintptr
	hr, _, _ = syscall.SyscallN(vtReader[6], reader, uintptr(uint32(mfFirstVideoStream)), uintptr(unsafe.Pointer(&curType)))
	if int32(hr) < 0 {
		comRelease(reader)
		return nil, fmt.Errorf("GetCurrentMediaType: 0x%08X", uint32(hr))
	}
	vtCur := comVTable(curType)
	var frameSize uint64
	hr, _, _ = syscall.SyscallN(vtCur[8], curType, uintptr(unsafe.Pointer(&guidMFMTFrameSize)), uintptr(unsafe.Pointer(&frameSize)))
	var rawStride uint32
	hrStride, _, _ := syscall.SyscallN(vtCur[7], curType, uintptr(unsafe.Pointer(&guidMFMTDefaultStride)), uintptr(unsafe.Pointer(&rawStride)))
	var frameRate uint64
	hrRate, _, _ := syscall.SyscallN(vtCur[8], curType, uintptr(unsafe.Pointer(&guidMFMTFrameRate)), uintptr(unsafe.Pointer(&frameRate)))
	comRelease(curType)
	if int32(hr) < 0 {
		comRelease(reader)
		return nil, fmt.Errorf("GetUINT64(FRAME_SIZE): 0x%08X", uint32(hr))
	}

	w := int(frameSize >> 32)
	h := int(frameSize & 0xFFFFFFFF)
	if w <= 0 || h <= 0 {
		comRelease(reader)
		return nil, fmt.Errorf("invalid frame size %dx%d", w, h)
	}

	fps := 24.0
	if int32(hrRate) >= 0 {
		num := float64(frameRate >> 32)
		den := float64(frameRate & 0xFFFFFFFF)
		if num > 0 && den > 0 {
			f := num / den
			if f >= 10 && f <= 120 {
				fps = f
			}
		}
	}

	stride := w * 4
	bufLen := w * h * 4
	if isNV12 {
		stride = w
		if int32(hrStride) >= 0 && int32(rawStride) > 0 {
			stride = int(int32(rawStride))
		}
		bufLen = stride * h * 3 / 2
	}

	return &MFVideoReader{
		reader: reader,
		width:  w,
		height: h,
		stride: stride,
		fps:    fps,
		isNV12: isNV12,
		buf:    make([]byte, bufLen),
	}, nil
}

func (r *MFVideoReader) Close() {
	if r != nil && r.reader != 0 {
		comRelease(r.reader)
		r.reader = 0
		r.buf = nil
	}
}

func (r *MFVideoReader) Rewind() error {
	if r == nil || r.reader == 0 {
		return nil
	}
	pv := propVariantI8{vt: 20, val: 0} // VT_I8 = 20
	vt := comVTable(r.reader)
	hr, _, _ := syscall.SyscallN(vt[8], r.reader, uintptr(unsafe.Pointer(&guidNull)), uintptr(unsafe.Pointer(&pv)))
	r.eof = false
	if int32(hr) < 0 {
		return fmt.Errorf("SetCurrentPosition(0): 0x%08X", uint32(hr))
	}
	return nil
}

// NextFrame decodes the next frame into r.buf and returns (buf, timestampNs, eof, err).
func (r *MFVideoReader) NextFrame() ([]byte, int64, bool, error) {
	return r.NextFrameInto(r.buf)
}

// NextFrameInto decodes the next frame directly into dst (zero extra 1.38 MB memcpy).
func (r *MFVideoReader) NextFrameInto(dst []byte) ([]byte, int64, bool, error) {
	if r == nil || r.reader == 0 {
		return nil, 0, true, fmt.Errorf("reader closed")
	}
	if len(dst) == 0 {
		dst = r.buf
	}
	vt := comVTable(r.reader)
	for attempts := 0; attempts < 8; attempts++ {
		var streamIdx uint32
		var flags uint32
		var ts100ns int64
		var sample uintptr
		hr, _, _ := syscall.SyscallN(
			vt[9],
			r.reader,
			uintptr(uint32(mfFirstVideoStream)),
			0,
			uintptr(unsafe.Pointer(&streamIdx)),
			uintptr(unsafe.Pointer(&flags)),
			uintptr(unsafe.Pointer(&ts100ns)),
			uintptr(unsafe.Pointer(&sample)),
		)
		if int32(hr) < 0 {
			return nil, 0, false, fmt.Errorf("ReadSample: 0x%08X", uint32(hr))
		}
		if (flags & mfReaderFlagEndOfStrm) != 0 {
			comRelease(sample)
			r.eof = true
			return nil, ts100ns * 100, true, nil
		}
		if sample == 0 || (flags&mfReaderFlagStreamTick) != 0 {
			comRelease(sample)
			continue
		}

		vtSample := comVTable(sample)
		var medBuf uintptr
		hr, _, _ = syscall.SyscallN(vtSample[41], sample, uintptr(unsafe.Pointer(&medBuf)))
		comRelease(sample)
		if int32(hr) < 0 || medBuf == 0 {
			return nil, 0, false, fmt.Errorf("ConvertToContiguousBuffer: 0x%08X", uint32(hr))
		}

		vtBuf := comVTable(medBuf)
		var pData uintptr
		var maxLen, curLen uint32
		hr, _, _ = syscall.SyscallN(vtBuf[3], medBuf, uintptr(unsafe.Pointer(&pData)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen)))
		if int32(hr) < 0 || pData == 0 {
			comRelease(medBuf)
			return nil, 0, false, fmt.Errorf("IMFMediaBuffer::Lock: 0x%08X", uint32(hr))
		}

		need := len(dst)
		if int(curLen) < need {
			need = int(curLen)
		}
		srcSlice := unsafe.Slice((*byte)(ptrFromUintptr(pData)), need)
		copy(dst[:need], srcSlice)

		syscall.SyscallN(vtBuf[4], medBuf)
		comRelease(medBuf)
		return dst, ts100ns * 100, false, nil
	}
	return nil, 0, false, fmt.Errorf("no video frame decoded")
}

// loadStaticImageFrame loads a fallback JPG/PNG image into an RGBA VideoFrame.
func loadStaticImageFrame(path string) (*VideoFrame, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	data := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			off := (y*w + x) * 4
			data[off] = byte(bl >> 8)
			data[off+1] = byte(g >> 8)
			data[off+2] = byte(r >> 8)
			data[off+3] = byte(a >> 8)
		}
	}
	return &VideoFrame{
		Width:  w,
		Height: h,
		Stride: w * 4,
		IsNV12: false,
		Data:   data,
	}, nil
}

// videoSlot holds one playing video (or static fallback) plus its playback timing.
type videoSlot struct {
	clipKey    string
	path       string
	reader     *MFVideoReader
	frame      VideoFrame
	hasFrame   bool
	keyEnabled bool
	flipX      bool
	loop       bool
	speed      float64
	startedAt  time.Time
	lastTsNs   int64
	ended      bool
	onEnd      func()
}

func (s *videoSlot) close() {
	if s.reader != nil {
		s.reader.Close()
		s.reader = nil
	}
	s.frame.Data = nil
	s.hasFrame = false
	s.onEnd = nil
}

// advance decodes frames up to the wall-clock playback timestamp.
// Returns (frameChanged, endCallbackToFire).
func (s *videoSlot) advance(now time.Time) (bool, func()) {
	if s.reader == nil || s.ended {
		return false, nil
	}
	speed := s.speed
	if speed <= 0.1 {
		speed = 1.0
	}
	elapsedNs := int64(float64(now.Sub(s.startedAt).Nanoseconds()) * speed)
	// Do not decode more than 4 catch-up frames in one tick.
	changed := false
	for steps := 0; steps < 4; steps++ {
		if s.hasFrame && s.lastTsNs >= elapsedNs {
			break
		}
		if len(s.frame.Data) != len(s.reader.buf) {
			s.frame.Data = make([]byte, len(s.reader.buf))
		}
		_, tsNs, eof, err := s.reader.NextFrameInto(s.frame.Data)
		if err != nil {
			s.ended = true
			cb := s.onEnd
			s.onEnd = nil
			return changed, cb
		}
		if eof {
			if s.loop {
				if err := s.reader.Rewind(); err != nil {
					// Fallback: reopen reader if SetCurrentPosition(0) fails so looping never freezes.
					if s.path != "" {
						s.reader.Close()
						s.reader = nil
						if rd, openErr := openMFVideoReader(s.path); openErr == nil {
							s.reader = rd
							s.startedAt = now
							s.lastTsNs = -1
							elapsedNs = 0
							continue
						}
					}
					return changed, nil
				}
				s.startedAt = now
				s.lastTsNs = -1
				elapsedNs = 0
				continue
			}
			s.ended = true
			cb := s.onEnd
			s.onEnd = nil
			return changed, cb
		}
		s.frame.Width = s.reader.width
		s.frame.Height = s.reader.height
		s.frame.Stride = s.reader.stride
		s.frame.IsNV12 = s.reader.isNV12
		s.hasFrame = true
		if tsNs <= s.lastTsNs && s.reader.fps > 0 {
			s.lastTsNs += int64(float64(time.Second) / s.reader.fps)
		} else {
			s.lastTsNs = tsNs
		}
		changed = true
	}
	return changed, nil
}

// VideoEngine manages the active video slot + optional crossfade slot, immediately closing
// inactive decoders on blend completion so total RAM stays flat and well under 100 MB.
// VideoEngine 管理主视频槽与短时淡入淡出副槽，淡入结束立刻释放旧解码器，确保内存长期平稳。
type VideoEngine struct {
	mu           sync.Mutex
	active       *videoSlot
	next         *videoSlot
	currentKey   string
	playGen      uint64
	mixStart     time.Time
	mixDuration  time.Duration
	isMixing     bool
	paused       bool
	forceDirty   bool
	lastTrimAt   time.Time
}

func newVideoEngine() *VideoEngine {
	return &VideoEngine{
		mixDuration: 220 * time.Millisecond,
		forceDirty:  true,
	}
}

func (e *VideoEngine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active != nil {
		e.active.close()
		e.active = nil
	}
	if e.next != nil {
		e.next.close()
		e.next = nil
	}
	e.isMixing = false
}

func (e *VideoEngine) SetPaused(paused bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.paused == paused {
		return
	}
	e.paused = paused
	if !paused {
		now := time.Now()
		if e.active != nil && e.active.reader != nil {
			e.active.startedAt = now.Add(-time.Duration(float64(e.active.lastTsNs) / math.Max(0.1, e.active.speed)))
		}
		e.forceDirty = true
	}
}

func (e *VideoEngine) SetMixDuration(d time.Duration) {
	e.mu.Lock()
	e.mixDuration = d
	e.mu.Unlock()
}

func (e *VideoEngine) CurrentClipKey() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.currentKey
}

// IsClipPlaying returns true only if clipKey is active and still has a live, non-ended decoder.
func (e *VideoEngine) IsClipPlaying(clipKey string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.currentKey != clipKey {
		return false
	}
	cur := e.active
	if e.isMixing && e.next != nil {
		cur = e.next
	}
	return cur != nil && cur.reader != nil && !cur.ended
}

func (e *VideoEngine) ActiveFlipX() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.isMixing && e.next != nil {
		return e.next.flipX
	}
	if e.active != nil {
		return e.active.flipX
	}
	return false
}

// PlayClip opens path in Media Foundation and smoothly crossfades from the active slot.
func (e *VideoEngine) PlayClip(clipKey, path string, loop bool, speed float64, flipX bool, keyEnabled bool, onEnd func()) bool {
	if path == "" {
		return false
	}
	e.mu.Lock()
	// Check the currently playing slot (e.next during a crossfade, otherwise e.active).
	// Must verify reader != nil && !ended so a closed or finished slot is NEVER mistaken for playing!
	curSlot := e.active
	if e.isMixing && e.next != nil {
		curSlot = e.next
	}
	if clipKey == e.currentKey && loop && curSlot != nil && curSlot.reader != nil && !curSlot.ended {
		if curSlot.flipX != flipX {
			curSlot.flipX = flipX
			e.forceDirty = true
		}
		e.mu.Unlock()
		return true
	}
	e.playGen++
	myGen := e.playGen
	// Close the active MFSourceReader BEFORE opening the incoming one (keeping active.frame intact
	// for the 180-220ms crossfade). This guarantees at most ONE H.264 decoder ever exists in RAM!
	if e.active != nil {
		e.active.onEnd = nil
		if e.active.reader != nil {
			e.active.reader.Close()
			e.active.reader = nil
		}
	}
	if e.next != nil {
		e.next.close()
		e.next = nil
	}
	e.isMixing = false
	e.currentKey = ""
	e.mu.Unlock()

	rd, err := openMFVideoReader(path)
	if err != nil {
		return false
	}
	// Decode the very first frame immediately so crossfade starts with real pixels (zero black flash).
	slot := &videoSlot{
		clipKey:    clipKey,
		path:       path,
		reader:     rd,
		keyEnabled: keyEnabled,
		flipX:      flipX,
		loop:       loop,
		speed:      speed,
		startedAt:  time.Now(),
		lastTsNs:   -1,
		onEnd:      onEnd,
	}
	buf, tsNs, eof, err := rd.NextFrame()
	if err != nil || eof {
		slot.close()
		return false
	}
	slot.frame = VideoFrame{
		Width:  rd.width,
		Height: rd.height,
		Stride: rd.stride,
		IsNV12: rd.isNV12,
		Data:   append([]byte(nil), buf...),
	}
	slot.hasFrame = true
	slot.lastTsNs = tsNs
	slot.startedAt = time.Now()

	e.mu.Lock()
	if e.playGen != myGen {
		// Superseded by a newer PlayClip/ShowAnchor while we were opening Media Foundation.
		e.mu.Unlock()
		slot.close()
		return false
	}
	e.currentKey = clipKey
	if e.active == nil {
		e.active = slot
		e.isMixing = false
	} else {
		if e.next != nil {
			e.next.close()
		}
		e.next = slot
		e.mixStart = time.Now()
		e.isMixing = true
	}
	e.forceDirty = true
	e.mu.Unlock()
	return true
}

// ShowAnchor displays a static fallback image (e.g. P_Green_Idle.jpg).
func (e *VideoEngine) ShowAnchor(key, path string, keyEnabled bool) bool {
	fr, err := loadStaticImageFrame(path)
	if err != nil {
		return false
	}
	slot := &videoSlot{
		clipKey:    key,
		frame:      *fr,
		hasFrame:   true,
		keyEnabled: keyEnabled,
	}
	e.mu.Lock()
	e.playGen++
	if e.active != nil {
		e.active.close()
	}
	if e.next != nil {
		e.next.close()
		e.next = nil
	}
	e.active = slot
	e.currentKey = key
	e.isMixing = false
	e.forceDirty = true
	e.mu.Unlock()
	return true
}

// renderSnapshot holds locked references for a single frame render pass.
type renderSnapshot struct {
	frameA     *VideoFrame
	keyA       bool
	flipA      bool
	frameB     *VideoFrame
	keyB       bool
	flipB      bool
	mix        float32
	isMixing   bool
	dirty      bool
}

// Tick advances decoders to now and returns whether a new frame should be rendered plus any onEnd callbacks.
func (e *VideoEngine) Tick(now time.Time) (bool, []func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.paused {
		return false, nil
	}
	dirty := e.forceDirty
	e.forceDirty = false
	var cbs []func()

	if e.active != nil {
		ch, cb := e.active.advance(now)
		if ch {
			dirty = true
		}
		if cb != nil {
			cbs = append(cbs, cb)
		}
	}
	if e.isMixing && e.next != nil {
		dirty = true
		ch, cb := e.next.advance(now)
		if ch {
			dirty = true
		}
		if cb != nil {
			cbs = append(cbs, cb)
		}
		dur := e.mixDuration
		if dur < 40*time.Millisecond {
			dur = 40 * time.Millisecond
		}
		if now.Sub(e.mixStart) >= dur {
			// Immediately close old decoder to keep total process RAM minimal!
			if e.active != nil {
				e.active.close()
			}
			e.active = e.next
			e.next = nil
			e.isMixing = false
			dirty = true
			if now.Sub(e.lastTrimAt) > 10*time.Second {
				e.lastTrimAt = now
				go debug.FreeOSMemory()
			}
		}
	}
	return dirty, cbs
}

// WithFrames locks the engine briefly while executing fn with the current frame pointers.
func (e *VideoEngine) WithFrames(now time.Time, fn func(snap renderSnapshot)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var snap renderSnapshot
	if e.active != nil && e.active.hasFrame {
		snap.frameA = &e.active.frame
		snap.keyA = e.active.keyEnabled
		snap.flipA = e.active.flipX
	}
	if e.isMixing && e.next != nil && e.next.hasFrame {
		snap.frameB = &e.next.frame
		snap.keyB = e.next.keyEnabled
		snap.flipB = e.next.flipX
		dur := e.mixDuration
		if dur < 40*time.Millisecond {
			dur = 40 * time.Millisecond
		}
		m := float32(now.Sub(e.mixStart).Seconds() / dur.Seconds())
		if m < 0 {
			m = 0
		}
		if m > 1 {
			m = 1
		}
		snap.mix = m
		snap.isMixing = true
	}
	fn(snap)
}

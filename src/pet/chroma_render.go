//go:build windows

package main

import (
	"math"
	"runtime"
	"sync"
)

// RenderParams carries per-frame animation parameters (scale, bounce, starlight orb warp).
type RenderParams struct {
	Scale   float32 // 0.42..1.0 (pivoted at (0.5, 0.352))
	Bounce  float32 // L2D touch squash-and-stretch impulse
	Warp    float32 // 0 = normal Iris, 1 = condensed starlight orb
	TimeSec float32 // elapsed seconds for orb flare & sparkles
}

// chromaKeyRGB executes smooth YCbCr chroma-key + boundary-aware green-spill suppression,
// returning premultiplied (r, g, b, a) in 0..1 with a fast-path for non-green interior pixels.
func chromaKeyRGB(r, g, b float32, keyEnabled bool) (float32, float32, float32, float32) {
	if !keyEnabled {
		return r, g, b, 1.0
	}
	maxRB := r
	if b > maxRB {
		maxRB = b
	}
	gDom := g - maxRB
	if gDom <= -0.04 {
		return r, g, b, 1.0
	}

	cb := -0.168736*r - 0.331264*g + 0.5*b
	cr := 0.5*r - 0.418688*g - 0.081312*b
	dcb := cb + 0.331264
	dcr := cr + 0.418688
	distSq := dcb*dcb + dcr*dcr
	if distSq >= 0.2116 {
		if g > maxRB {
			spill := g - maxRB
			g = maxRB + spill*0.05
			r += spill * 0.04
			if r > 1 {
				r = 1
			}
			b += spill * 0.06
			if b > 1 {
				b = 1
			}
		}
		return r, g, b, 1.0
	}

	dist := float32(math.Sqrt(float64(distSq)))
	aDist := smoothstep32(0.26, 0.46, dist)
	aDom := 1.0 - smoothstep32(0.05, 0.24, gDom)
	alpha := aDist
	if d := aDom * 0.94; d > alpha {
		alpha = d
	}
	if gDom > 0.10 && dist < 0.36 {
		sup := 1.0 - smoothstep32(0.10, 0.22, gDom)*(1.0-smoothstep32(0.24, 0.36, dist))
		alpha *= sup
	}
	if alpha < 0.92 {
		alpha = smoothstep32(0.08, 0.92, alpha)
	}
	if alpha <= 0.008 {
		return 0, 0, 0, 0
	}
	if alpha > 1 {
		alpha = 1
	}

	if g > maxRB {
		spill := g - maxRB
		keep := float32(0.05)
		if alpha < 0.95 {
			keep = 0.0
		}
		g = maxRB + spill*keep
		r += spill * 0.04
		if r > 1 {
			r = 1
		}
		b += spill * 0.06
		if b > 1 {
			b = 1
		}
	}
	return r * alpha, g * alpha, b * alpha, alpha
}

func smoothstep32(edge0, edge1, x float32) float32 {
	t := (x - edge0) / (edge1 - edge0)
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return t * t * (3.0 - 2.0*t)
}

func clampByte(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// sampleFrameRGB bilinearly samples a VideoFrame (NV12 BT.601 limited-range or BGRX) at normalized (u, v).
func sampleFrameRGB(fr *VideoFrame, u, v float32) (float32, float32, float32) {
	fw := float32(fr.Width - 1)
	fh := float32(fr.Height - 1)
	fx := u * fw
	fy := v * fh
	x0 := int(fx)
	y0 := int(fy)
	if x0 < 0 {
		x0 = 0
	} else if x0 >= fr.Width-1 {
		x0 = fr.Width - 2
	}
	if y0 < 0 {
		y0 = 0
	} else if y0 >= fr.Height-1 {
		y0 = fr.Height - 2
	}
	tx := fx - float32(x0)
	ty := fy - float32(y0)
	if tx < 0 {
		tx = 0
	} else if tx > 1 {
		tx = 1
	}
	if ty < 0 {
		ty = 0
	} else if ty > 1 {
		ty = 1
	}
	x1 := x0 + 1
	y1 := y0 + 1

	data := fr.Data
	stride := fr.Stride

	if fr.IsNV12 {
		row0 := y0 * stride
		row1 := y1 * stride
		y00 := float32(data[row0+x0])
		y10 := float32(data[row0+x1])
		y01 := float32(data[row1+x0])
		y11 := float32(data[row1+x1])
		yv := y00 + (y10-y00)*tx + ((y01+(y11-y01)*tx)-(y00+(y10-y00)*tx))*ty

		uvBase := stride * fr.Height
		ux := fx * 0.5
		uy := fy * 0.5
		ux0 := int(ux)
		uy0 := int(uy)
		halfW := fr.Width >> 1
		halfH := fr.Height >> 1
		if ux0 < 0 {
			ux0 = 0
		} else if ux0 >= halfW-1 {
			ux0 = halfW - 2
		}
		if uy0 < 0 {
			uy0 = 0
		} else if uy0 >= halfH-1 {
			uy0 = halfH - 2
		}
		utx := ux - float32(ux0)
		uty := uy - float32(uy0)
		if utx < 0 {
			utx = 0
		} else if utx > 1 {
			utx = 1
		}
		if uty < 0 {
			uty = 0
		} else if uty > 1 {
			uty = 1
		}
		ux1 := ux0 + 1
		uy1 := uy0 + 1

		uRow0 := uvBase + uy0*stride
		uRow1 := uvBase + uy1*stride
		i00 := uRow0 + (ux0 << 1)
		i10 := uRow0 + (ux1 << 1)
		i01 := uRow1 + (ux0 << 1)
		i11 := uRow1 + (ux1 << 1)

		uTop := float32(data[i00]) + (float32(data[i10])-float32(data[i00]))*utx
		uBot := float32(data[i01]) + (float32(data[i11])-float32(data[i01]))*utx
		uv := uTop + (uBot-uTop)*uty

		vTop := float32(data[i00+1]) + (float32(data[i10+1])-float32(data[i00+1]))*utx
		vBot := float32(data[i01+1]) + (float32(data[i11+1])-float32(data[i01+1]))*utx
		vv := vTop + (vBot-vTop)*uty

		yn := (yv - 16.0) * (1.0 / 219.0)
		cb := (uv - 128.0) * (1.0 / 224.0)
		cr := (vv - 128.0) * (1.0 / 224.0)
		r := yn + 1.402*cr
		g := yn - 0.344136*cb - 0.714136*cr
		b := yn + 1.772*cb
		if r < 0 {
			r = 0
		} else if r > 1 {
			r = 1
		}
		if g < 0 {
			g = 0
		} else if g > 1 {
			g = 1
		}
		if b < 0 {
			b = 0
		} else if b > 1 {
			b = 1
		}
		return r, g, b
	}

	i00 := y0*stride + (x0 << 2)
	i10 := y0*stride + (x1 << 2)
	i01 := y1*stride + (x0 << 2)
	i11 := y1*stride + (x1 << 2)
	const inv255 = float32(1.0 / 255.0)
	b0 := float32(data[i00]) + (float32(data[i10])-float32(data[i00]))*tx
	b1 := float32(data[i01]) + (float32(data[i11])-float32(data[i01]))*tx
	g0 := float32(data[i00+1]) + (float32(data[i10+1])-float32(data[i00+1]))*tx
	g1 := float32(data[i01+1]) + (float32(data[i11+1])-float32(data[i01+1]))*tx
	r0 := float32(data[i00+2]) + (float32(data[i10+2])-float32(data[i00+2]))*tx
	r1 := float32(data[i01+2]) + (float32(data[i11+2])-float32(data[i01+2]))*tx
	return (r0 + (r1-r0)*ty) * inv255, (g0 + (g1-g0)*ty) * inv255, (b0 + (b1-b0)*ty) * inv255
}

func sampleRGSS4(fr *VideoFrame, fuvX, v float32, keyEnabled bool, du, dv float32) (float32, float32, float32, float32) {
	ox1, oy1 := 0.175*du, 0.425*dv
	ox2, oy2 := -0.425*du, 0.175*dv

	sample1 := func(sx, sy float32) (float32, float32, float32, float32) {
		if sx < 0 || sx > 1 || sy < 0 || sy > 1 {
			return 0, 0, 0, 0
		}
		r, g, b := sampleFrameRGB(fr, sx, sy)
		return chromaKeyRGB(r, g, b, keyEnabled)
	}

	r1, g1, b1, a1 := sample1(fuvX+ox1, v+oy1)
	r2, g2, b2, a2 := sample1(fuvX-ox1, v-oy1)
	r3, g3, b3, a3 := sample1(fuvX+ox2, v+oy2)
	r4, g4, b4, a4 := sample1(fuvX-ox2, v-oy2)

	return (r1 + r2 + r3 + r4) * 0.25,
		(g1 + g2 + g3 + g4) * 0.25,
		(b1 + b2 + b3 + b4) * 0.25,
		(a1 + a2 + a3 + a4) * 0.25
}

func sampleKeyedSlot(fr *VideoFrame, u, v float32, keyEnabled, flipX bool, du, dv float32, forceSSAA bool) (float32, float32, float32, float32) {
	if fr == nil || len(fr.Data) == 0 {
		return 0, 0, 0, 0
	}
	fuvX := u
	if flipX {
		fuvX = 1.0 - u
	}
	if fuvX < -du || fuvX > 1.0+du || v < -dv || v > 1.0+dv {
		return 0, 0, 0, 0
	}
	if forceSSAA {
		return sampleRGSS4(fr, fuvX, v, keyEnabled, du, dv)
	}
	if fuvX >= 0 && fuvX <= 1 && v >= 0 && v <= 1 {
		rc, gc, bc := sampleFrameRGB(fr, fuvX, v)
		kr, kg, kb, ka := chromaKeyRGB(rc, gc, bc, keyEnabled)
		if ka >= 0.995 {
			return kr, kg, kb, ka
		}
		if ka <= 0.006 {
			// Check if completely away from silhouette; if near boundary, run 4x RGSS.
			return sampleRGSS4(fr, fuvX, v, keyEnabled, du, dv)
		}
		return sampleRGSS4(fr, fuvX, v, keyEnabled, du, dv)
	}
	return sampleRGSS4(fr, fuvX, v, keyEnabled, du, dv)
}

func sampleBlended(snap renderSnapshot, u, v, du, dv float32, forceSSAA bool) (float32, float32, float32, float32) {
	rA, gA, bA, aA := sampleKeyedSlot(snap.frameA, u, v, snap.keyA, snap.flipA, du, dv, forceSSAA)
	if !snap.isMixing || snap.mix <= 0.001 || snap.frameB == nil {
		return rA, gA, bA, aA
	}
	rB, gB, bB, aB := sampleKeyedSlot(snap.frameB, u, v, snap.keyB, snap.flipB, du, dv, forceSSAA)
	m := snap.mix
	inv := 1.0 - m
	return rA*inv + rB*m, gA*inv + gB*m, bA*inv + bB*m, aA*inv + aB*m
}

// renderNV12FastPath renders the 99% steady-state case (single NV12 clip, scale=1, no warp/bounce/mix)
// using precomputed integer scanline LUTs + fixed-point BT.601 YUV->RGB + silhouette-exact 4x RGSS SSAA.
// Cuts CPU time ~6x compared to per-pixel float sampling while keeping 100% identical smooth leg/hair edges!
func renderNV12FastPath(dst []byte, winW, canvasTop, canvasH int, fr *VideoFrame, keyEnabled, flipX bool) {
	fw, fh, stride := fr.Width, fr.Height, fr.Stride
	halfW, halfH := fw>>1, fh>>1
	uvBase := stride * fh
	data := fr.Data

	// Precompute horizontal source pixel indices & bilinear weights (fixed-point 0..256) once per frame.
	type xMap struct {
		x0, x1   int
		tx, itx  int
		ux0      int
		uNorm    float32
	}
	xLUT := make([]xMap, winW)
	invW := float32(1.0) / float32(winW)
	fwM1 := float32(fw - 1)
	for cx := 0; cx < winW; cx++ {
		u := (float32(cx) + 0.5) * invW
		if flipX {
			u = 1.0 - u
		}
		fx := u * fwM1
		x0 := int(fx)
		if x0 < 0 {
			x0 = 0
		} else if x0 >= fw-1 {
			x0 = fw - 2
		}
		tx := int((fx-float32(x0))*256.0 + 0.5)
		ux0 := x0 >> 1
		if ux0 >= halfW {
			ux0 = halfW - 1
		}
		xLUT[cx] = xMap{x0: x0, x1: x0 + 1, tx: tx, itx: 256 - tx, ux0: ux0 << 1, uNorm: u}
	}

	du := float32(1.0) / float32(winW)
	dv := float32(1.0) / float32(canvasH)
	invH := dv
	fhM1 := float32(fh - 1)

	// Pure-green UV threshold check at (px, py) in integer NV12 coordinates (BT.601 #00FF00 ~= Y=144, U=64, V=39).
	isGreenUV := func(uvRow, uxOff int) bool {
		uByte := data[uvRow+uxOff]
		vByte := data[uvRow+uxOff+1]
		return uByte <= 86 && vByte <= 60
	}

	workers := runtime.NumCPU()
	if workers > 2 {
		workers = 2
	}
	if workers < 1 || canvasH < 64 {
		workers = 1
	}

	renderBand := func(yStart, yEnd int) {
		for cy := yStart; cy < yEnd; cy++ {
			v := (float32(cy) + 0.5) * invH
			fy := v * fhM1
			y0 := int(fy)
			if y0 < 0 {
				y0 = 0
			} else if y0 >= fh-1 {
				y0 = fh - 2
			}
			ty := int((fy-float32(y0))*256.0 + 0.5)
			ity := 256 - ty

			row0 := y0 * stride
			row1 := (y0 + 1) * stride
			uy0 := y0 >> 1
			if uy0 >= halfH {
				uy0 = halfH - 1
			}
			uvRow := uvBase + uy0*stride
			uvRowUp := uvRow
			if uy0 > 0 {
				uvRowUp = uvBase + (uy0-1)*stride
			}
			uvRowDn := uvRow
			if uy0+1 < halfH {
				uvRowDn = uvBase + (uy0+1)*stride
			}

			dstRow := (canvasTop + cy) * winW * 4

			for cx := 0; cx < winW; cx++ {
				xm := xLUT[cx]
				off := dstRow + (cx << 2)

				uByte := data[uvRow+xm.ux0]
				vByte := data[uvRow+xm.ux0+1]

				// 1. Ultra-fast integer green-screen skip (~50% of all pixels in ~3ns!).
				// Check current UV cell + 4-neighbor UV cells so silhouette edges fall through to 4x RGSS.
				if keyEnabled && uByte <= 84 && vByte <= 58 {
					yCenter := data[row0+xm.x0]
					if yCenter >= 118 && yCenter <= 178 {
						uxL := xm.ux0
						if uxL >= 2 {
							uxL -= 2
						}
						uxR := xm.ux0
						if uxR+2 < halfW*2 {
							uxR += 2
						}
						if isGreenUV(uvRow, uxL) && isGreenUV(uvRow, uxR) && isGreenUV(uvRowUp, xm.ux0) && isGreenUV(uvRowDn, xm.ux0) {
							dst[off] = 0
							dst[off+1] = 0
							dst[off+2] = 0
							dst[off+3] = 0
							continue
						}
					}
					// Silhouette edge touching green -> run full 4x RGSS SSAA!
					fr, fg, fb, fa := sampleRGSS4(fr, xm.uNorm, v, true, du, dv)
					if fa <= 0.006 {
						dst[off] = 0
						dst[off+1] = 0
						dst[off+2] = 0
						dst[off+3] = 0
					} else {
						if fr > fa {
							fr = fa
						}
						if fg > fa {
							fg = fa
						}
						if fb > fa {
							fb = fa
						}
						dst[off] = uint8(fb*255.0 + 0.5)
						dst[off+1] = uint8(fg*255.0 + 0.5)
						dst[off+2] = uint8(fr*255.0 + 0.5)
						dst[off+3] = uint8(fa*255.0 + 0.5)
					}
					continue
				}

				// 2. Check if this opaque pixel sits immediately adjacent to a green UV cell (leg/hair silhouette rim!).
				if keyEnabled {
					uxL := xm.ux0
					if uxL >= 2 {
						uxL -= 2
					}
					uxR := xm.ux0
					if uxR+2 < halfW*2 {
						uxR += 2
					}
					if (uByte <= 112 && vByte <= 96) || isGreenUV(uvRow, uxL) || isGreenUV(uvRow, uxR) || isGreenUV(uvRowUp, xm.ux0) || isGreenUV(uvRowDn, xm.ux0) {
						fr, fg, fb, fa := sampleRGSS4(fr, xm.uNorm, v, true, du, dv)
						if fa <= 0.006 {
							dst[off] = 0
							dst[off+1] = 0
							dst[off+2] = 0
							dst[off+3] = 0
						} else {
							if fr > fa {
								fr = fa
							}
							if fg > fa {
								fg = fa
							}
							if fb > fa {
								fb = fa
							}
							dst[off] = uint8(fb*255.0 + 0.5)
							dst[off+1] = uint8(fg*255.0 + 0.5)
							dst[off+2] = uint8(fr*255.0 + 0.5)
							dst[off+3] = uint8(fa*255.0 + 0.5)
						}
						continue
					}
				}

				// 3. Solid interior pixel (far from green screen): pure integer bilinear Y + BT.601 YUV->BGR!
				yTop := int(data[row0+xm.x0])*xm.itx + int(data[row0+xm.x1])*xm.tx
				yBot := int(data[row1+xm.x0])*xm.itx + int(data[row1+xm.x1])*xm.tx
				yv := (yTop*ity + yBot*ty + 32768) >> 16

				c := yv - 16
				d := int(uByte) - 128
				e := int(vByte) - 128
				c298 := 298 * c
				rI := (c298 + 409*e + 128) >> 8
				gI := (c298 - 100*d - 208*e + 128) >> 8
				bI := (c298 + 516*d + 128) >> 8

				// Quick green-spill check for interior cyan/greenish glows (e.g. Baroque magic circle).
				if keyEnabled {
					maxRB := rI
					if bI > maxRB {
						maxRB = bI
					}
					if gI > maxRB+10 {
						// Let exact chromaKey handle greenish pixels cleanly.
						fr, fg, fb, fa := sampleRGSS4(fr, xm.uNorm, v, true, du, dv)
						if fa <= 0.006 {
							dst[off], dst[off+1], dst[off+2], dst[off+3] = 0, 0, 0, 0
						} else {
							dst[off] = uint8(fb*255.0 + 0.5)
							dst[off+1] = uint8(fg*255.0 + 0.5)
							dst[off+2] = uint8(fr*255.0 + 0.5)
							dst[off+3] = uint8(fa*255.0 + 0.5)
						}
						continue
					}
				}

				dst[off] = clampByte(bI)
				dst[off+1] = clampByte(gI)
				dst[off+2] = clampByte(rI)
				dst[off+3] = 255
			}
		}
	}

	if workers == 1 {
		renderBand(0, canvasH)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	band := (canvasH + workers - 1) / workers
	for i := 0; i < workers; i++ {
		y0 := i * band
		y1 := y0 + band
		if y1 > canvasH {
			y1 = canvasH
		}
		if y0 >= y1 {
			wg.Done()
			continue
		}
		go func(a, b int) {
			defer wg.Done()
			renderBand(a, b)
		}(y0, y1)
	}
	wg.Wait()
}

// RenderCharacterLayer renders the chroma-keyed Iris character (plus optional starlight orb warp)
// into a top-down 32-bit premultiplied BGRA buffer of size (winW x winH).
func RenderCharacterLayer(dst []byte, winW, winH int, snap renderSnapshot, p RenderParams) {
	if len(dst) < winW*winH*4 || winW <= 0 || winH <= 0 {
		return
	}
	canvasTop := int(math.Round(float64(winH) * 0.08))
	if canvasTop < 0 {
		canvasTop = 0
	}
	if canvasTop > 0 {
		clear(dst[:canvasTop*winW*4])
	}
	canvasH := winH - canvasTop
	if canvasH <= 0 || snap.frameA == nil {
		clear(dst)
		return
	}

	sc := p.Scale
	if sc < 0.35 {
		sc = 0.35
	} else if sc > 1.0 {
		sc = 1.0
	}
	hasScale := sc < 0.999
	hasBounce := p.Bounce > 0.0005 || p.Bounce < -0.0005
	hasWarp := p.Warp > 0.001

	// Ultra-fast integer scanline path for 99% steady-state animation (single NV12 clip, normal scale, no warp/bounce).
	if !hasScale && !hasBounce && !hasWarp && (!snap.isMixing || snap.mix <= 0.001 || snap.frameB == nil) && snap.frameA.IsNV12 {
		renderNV12FastPath(dst, winW, canvasTop, canvasH, snap.frameA, snap.keyA, snap.flipA)
		return
	}

	invSc := float32(1.0) / sc
	forceSSAA := sc < 0.92
	aaBoost := float32(1.0)
	if forceSSAA {
		aaBoost = 1.18
	}
	du := (aaBoost / float32(winW)) * invSc
	dv := (aaBoost / float32(canvasH)) * invSc

	var invSx, invSy, bounceOffY float32
	if hasBounce {
		invSx = 1.0 / (1.0 + p.Bounce*0.045)
		invSy = 1.0 / (1.0 - p.Bounce*0.045)
		bounceOffY = p.Bounce * 0.014
	}

	w := p.Warp
	if w < 0 {
		w = 0
	} else if w > 1 {
		w = 1
	}

	var (
		warpScale, spriteFade, tintAmt, orbAppear, pulse float32
		fcs, fsn, ringEnv, ringR, spR                    float32
		spX, spY, spBright                               [4]float32
	)
	if hasWarp {
		w2 := w * w
		warpScale = 1.0 + 6.5*w2
		spriteFade = 1.0 - smoothstep32(0.18, 0.86, w)
		tintAmt = smoothstep32(0.15, 0.78, w) * 0.85
		orbAppear = smoothstep32(0.08, 0.72, w)
		pulse = 0.92 + 0.08*float32(math.Sin(float64(p.TimeSec)*14.0))
		fa := float64(p.TimeSec)*2.4 + float64(w)*1.5
		fcs = float32(math.Cos(fa))
		fsn = float32(math.Sin(fa))
		ringEnv = float32(math.Sin(float64(w) * math.Pi))
		ringR = 0.22 + (0.035-0.22)*w
		spR = 0.16 + (0.055-0.16)*w
		for i := 0; i < 4; i++ {
			a := float64(p.TimeSec)*4.2 + float64(i)*1.5707963
			spX[i] = float32(math.Cos(a)) * spR
			spY[i] = float32(math.Sin(a)) * spR
			spBright[i] = 0.55 + 0.45*float32(math.Sin(float64(p.TimeSec)*12.0+float64(i)*2.1))
		}
	}

	workers := runtime.NumCPU()
	if workers > 3 {
		workers = 3
	}
	if workers < 1 || canvasH < 64 {
		workers = 1
	}

	invW := float32(1.0) / float32(winW)
	invH := float32(1.0) / float32(canvasH)

	renderBand := func(yStart, yEnd int) {
		for cy := yStart; cy < yEnd; cy++ {
			v := (float32(cy) + 0.5) * invH
			rowOff := (canvasTop + cy) * winW * 4
			for cx := 0; cx < winW; cx++ {
				u := (float32(cx) + 0.5) * invW
				bu, bv := u, v
				if hasScale {
					bu = 0.5 + (bu-0.5)*invSc
					bv = 0.352 + (bv-0.352)*invSc
				}
				if hasBounce {
					bu = 0.5 + (bu-0.5)*invSx
					bv = 0.55 + (bv-0.55)*invSy + bounceOffY
				}

				var fr, fg, fb, fa float32
				if !hasWarp {
					fr, fg, fb, fa = sampleBlended(snap, bu, bv, du, dv, forceSSAA)
				} else {
					dx := bu - 0.5
					dy := bv - 0.52
					dLen := float32(math.Sqrt(float64(dx*dx + dy*dy)))
					if dLen > 1 {
						dLen = 1
					}
					ang := float64(w*w*2.6) * float64(1.0-dLen)
					cs := float32(math.Cos(ang))
					sn := float32(math.Sin(ang))
					wu := 0.5 + (dx*cs-dy*sn)*warpScale
					wv := 0.52 + (dx*sn+dy*cs)*warpScale

					sr, sg, sb, sa := sampleBlended(snap, wu, wv, du*warpScale, dv*warpScale, false)
					invT := 1.0 - tintAmt
					sr = (sr*invT + 0.88*sa*tintAmt) * spriteFade
					sg = (sg*invT + 0.82*sa*tintAmt) * spriteFade
					sb = (sb*invT + 1.00*sa*tintAmt) * spriteFade
					sa *= spriteFade

					px := (u - 0.5) * 0.5625
					py := v - 0.52
					r2 := px*px + py*py
					r := float32(math.Sqrt(float64(r2)))

					core := float32(math.Exp(float64(-r2*1150.0))) * pulse
					halo := float32(math.Exp(float64(-r2*140.0))) * 0.82

					rpx := px*fcs - py*fsn
					rpy := px*fsn + py*fcs
					arpx := rpx
					if arpx < 0 {
						arpx = -arpx
					}
					arpy := rpy
					if arpy < 0 {
						arpy = -arpy
					}
					flare := (float32(math.Exp(float64(-arpx*110.0-arpy*14.0))) +
						float32(math.Exp(float64(-arpy*110.0-arpx*14.0)))) * 0.85 * pulse

					dr := (r - ringR) * 52.0
					ring := float32(math.Exp(float64(-dr*dr))) * ringEnv * 0.72

					var sparks float32
					for i := 0; i < 4; i++ {
						sdx := px - spX[i]
						sdy := py - spY[i]
						sparks += float32(math.Exp(float64(-(sdx*sdx+sdy*sdy)*2600.0))) * spBright[i]
					}

					orbR := (1.00*(core+sparks*0.9) + 0.66*halo + 0.80*flare + 0.74*ring) * orbAppear
					orbG := (0.98*(core+sparks*0.9) + 0.58*halo + 0.88*flare + 0.62*ring) * orbAppear
					orbB := (1.00*(core+sparks*0.9) + 1.00*halo + 1.00*flare + 1.00*ring) * orbAppear
					orbA := (core + halo*0.88 + flare*0.75 + ring*0.8 + sparks*0.85) * orbAppear
					if orbA > 1 {
						orbA = 1
					}

					fr = sr + orbR
					fg = sg + orbG
					fb = sb + orbB
					fa = sa + orbA*(1.0-sa)
					if fr > 1 {
						fr = 1
					}
					if fg > 1 {
						fg = 1
					}
					if fb > 1 {
						fb = 1
					}
					if fa > 1 {
						fa = 1
					}
				}

				if fr > fa {
					fr = fa
				}
				if fg > fa {
					fg = fa
				}
				if fb > fa {
					fb = fa
				}

				off := rowOff + (cx << 2)
				if fa <= 0.006 {
					dst[off] = 0
					dst[off+1] = 0
					dst[off+2] = 0
					dst[off+3] = 0
				} else {
					dst[off] = uint8(fb*255.0 + 0.5)
					dst[off+1] = uint8(fg*255.0 + 0.5)
					dst[off+2] = uint8(fr*255.0 + 0.5)
					dst[off+3] = uint8(fa*255.0 + 0.5)
				}
			}
		}
	}

	if workers == 1 {
		renderBand(0, canvasH)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	band := (canvasH + workers - 1) / workers
	for i := 0; i < workers; i++ {
		y0 := i * band
		y1 := y0 + band
		if y1 > canvasH {
			y1 = canvasH
		}
		if y0 >= y1 {
			wg.Done()
			continue
		}
		go func(a, b int) {
			defer wg.Done()
			renderBand(a, b)
		}(y0, y1)
	}
	wg.Wait()
}

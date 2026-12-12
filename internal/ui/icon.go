package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"

	"tide-node/internal/core"
)

// makeTrayIcon renders the unified Tide Node rounded-square icon at 64x64 for crisp high-DPI
// Windows taskbar tray rendering, using the corner indicator dot color to reflect node state.
func makeTrayIcon(st core.NodeState) []byte {
	var dot color.NRGBA
	switch st {
	case core.StateReady:
		dot = color.NRGBA{R: 16, G: 185, B: 129, A: 255} // Emerald green (online)
	case core.StateDND:
		dot = color.NRGBA{R: 245, G: 158, B: 11, A: 255} // Amber (DND)
	default:
		dot = color.NRGBA{R: 148, G: 163, B: 184, A: 255} // Slate gray (starting/stopping)
	}
	return renderTideIcon(64, dot)
}

// makeAppIcon renders the 64x64 rounded-square Tide Node icon for the Windows titlebar & taskbar.
func makeAppIcon() []byte {
	return renderTideIcon(64, color.NRGBA{R: 16, G: 185, B: 129, A: 255})
}

// renderTideIcon draws the unified Tide Node emblem (matching cmd/app/*.syso):
// deep slate rounded square + twin white tide waves + top-right state indicator dot.
func renderTideIcon(size int, dotColor color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bg := color.NRGBA{R: 15, G: 23, B: 42, A: 255}
	fg := color.NRGBA{R: 255, G: 255, B: 255, A: 255}

	fs := float64(size)
	r := fs * 0.22

	// Draw anti-aliased rounded square background.
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x), float64(y)
			var dist float64
			switch {
			case fx < r && fy < r:
				dist = math.Hypot(fx-r, fy-r) - r
			case fx > fs-1-r && fy < r:
				dist = math.Hypot(fx-(fs-1-r), fy-r) - r
			case fx < r && fy > fs-1-r:
				dist = math.Hypot(fx-r, fy-(fs-1-r)) - r
			case fx > fs-1-r && fy > fs-1-r:
				dist = math.Hypot(fx-(fs-1-r), fy-(fs-1-r)) - r
			default:
				dist = -1
			}
			if dist <= 0 {
				img.SetNRGBA(x, y, bg)
			} else if dist < 1.0 {
				a := uint8(math.Round((1.0 - dist) * 255.0))
				img.SetNRGBA(x, y, color.NRGBA{R: bg.R, G: bg.G, B: bg.B, A: a})
			}
		}
	}

	// Draw twin tide waves.
	xMin := int(math.Round(fs * 0.20))
	xMax := int(math.Round(fs * 0.79))
	thick := max(1, int(math.Round(fs*0.036)))
	for _, yRatio := range []float64{0.40, 0.62} {
		yOff := fs * yRatio
		amp := fs * 0.08
		for x := xMin; x <= xMax; x++ {
			t := float64(x-xMin) / float64(max(1, xMax-xMin)) * 2.0 * math.Pi
			wy := int(math.Round(yOff + amp*math.Sin(t)))
			for dy := -thick; dy <= thick; dy++ {
				if wy+dy >= 2 && wy+dy < size-2 {
					img.SetNRGBA(x, wy+dy, fg)
				}
			}
		}
	}

	// Draw anti-aliased state dot in the top-right corner.
	dotX, dotY, dotR := fs*0.77, fs*0.23, fs*0.095
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			d := math.Hypot(float64(x)-dotX, float64(y)-dotY) - dotR
			if d <= 0 {
				img.SetNRGBA(x, y, dotColor)
			} else if d < 1.0 {
				blend := 1.0 - d
				cur := img.NRGBAAt(x, y)
				out := color.NRGBA{
					R: uint8(math.Round(float64(cur.R)*(1-blend) + float64(dotColor.R)*blend)),
					G: uint8(math.Round(float64(cur.G)*(1-blend) + float64(dotColor.G)*blend)),
					B: uint8(math.Round(float64(cur.B)*(1-blend) + float64(dotColor.B)*blend)),
					A: max(cur.A, uint8(math.Round(blend*255.0))),
				}
				img.SetNRGBA(x, y, out)
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

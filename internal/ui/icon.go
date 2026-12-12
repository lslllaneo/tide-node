package ui

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"

	"tide-node/internal/core"
)

// makeTrayIcon renders a crisp 32x32 PNG icon reflecting the current node state,
// avoiding external asset files so tide-node compiles to a single portable .exe.
func makeTrayIcon(st core.NodeState) []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	var bg, fg color.NRGBA
	switch st {
	case core.StateReady:
		bg = color.NRGBA{R: 16, G: 185, B: 129, A: 255} // Emerald green
		fg = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	case core.StateDND:
		bg = color.NRGBA{R: 245, G: 158, B: 11, A: 255} // Amber DND
		fg = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	default:
		bg = color.NRGBA{R: 100, G: 116, B: 139, A: 255} // Slate gray
		fg = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	}

	cx, cy := 15.5, 15.5
	radius := 13.5
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			dist := math.Hypot(dx, dy)
			if dist <= radius {
				img.SetNRGBA(x, y, bg)
			}
		}
	}

	// Draw a minimalist tide wave (or horizontal pause bar in DND) inside the circle.
	if st == core.StateDND {
		for y := 14; y <= 17; y++ {
			for x := 8; x <= 23; x++ {
				img.SetNRGBA(x, y, fg)
			}
		}
	} else {
		for x := 7; x <= 24; x++ {
			t := float64(x-7) / 17.0 * 2.0 * math.Pi
			wy := int(math.Round(15.5 + 4.0*math.Sin(t)))
			for dy := -1; dy <= 1; dy++ {
				if wy+dy >= 6 && wy+dy <= 25 {
					img.SetNRGBA(x, wy+dy, fg)
				}
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// makeAppIcon renders a crisp 64x64 rounded-square Tide Node icon for the Windows titlebar & taskbar.
func makeAppIcon() []byte {
	const size = 64
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bg := color.NRGBA{R: 15, G: 23, B: 42, A: 255}
	accent := color.NRGBA{R: 16, G: 185, B: 129, A: 255}
	fg := color.NRGBA{R: 255, G: 255, B: 255, A: 255}

	const r = 14.0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x), float64(y)
			inside := true
			switch {
			case fx < r && fy < r:
				inside = math.Hypot(fx-r, fy-r) <= r
			case fx > size-1-r && fy < r:
				inside = math.Hypot(fx-(size-1-r), fy-r) <= r
			case fx < r && fy > size-1-r:
				inside = math.Hypot(fx-r, fy-(size-1-r)) <= r
			case fx > size-1-r && fy > size-1-r:
				inside = math.Hypot(fx-(size-1-r), fy-(size-1-r)) <= r
			}
			if inside {
				img.SetNRGBA(x, y, bg)
			}
		}
	}

	// Draw two clean tide waves + an emerald node dot.
	for _, yOff := range []float64{25.0, 39.0} {
		for x := 13; x <= 50; x++ {
			t := float64(x-13) / 37.0 * 2.0 * math.Pi
			wy := int(math.Round(yOff + 5.0*math.Sin(t)))
			for dy := -2; dy <= 2; dy++ {
				if wy+dy >= 8 && wy+dy <= 55 {
					img.SetNRGBA(x, wy+dy, fg)
				}
			}
		}
	}
	for y := 10; y <= 20; y++ {
		for x := 44; x <= 54; x++ {
			if math.Hypot(float64(x)-49.0, float64(y)-15.0) <= 4.5 {
				img.SetNRGBA(x, y, accent)
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

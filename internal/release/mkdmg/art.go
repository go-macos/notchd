package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
)

// The window of the disk image: the background's own size, because the Finder
// draws the picture unscaled from the top-left corner.
const (
	windowW = 600
	windowH = 400
)

// Icon centres on the volume, measured in the window's coordinates.
const (
	appX, appY   = 160, 190
	linkX, linkY = 440, 190
)

// pngEncode is the encoder, a seam so a test can make it fail.
var pngEncode = png.Encode

func encode(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	err := pngEncode(&b, img)
	return b.Bytes(), err
}

// iconPNG draws the application's icon at size x size: a dark rounded square
// with the notch cut into the top edge, as a MacBook screen shows it. It is
// computed, not stored, so there is no binary asset to keep in step.
func iconPNG(size int) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	radius := s * 0.22
	inside := func(x, y float64) bool {
		// A rounded square inset by 6% of the size.
		lo, hi := s*0.06, s*0.94
		// Outside [lo,hi] the clamped centre is at least radius away, so the
		// distance test below already refuses the point.
		cx := clamp(x, lo+radius, hi-radius)
		cy := clamp(y, lo+radius, hi-radius)
		dx, dy := x-cx, y-cy
		return dx*dx+dy*dy <= radius*radius
	}
	body := color.RGBA{R: 0x2b, G: 0x3a, B: 0x55, A: 0xff}
	notch := color.RGBA{R: 0x05, G: 0x05, B: 0x08, A: 0xff}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			if !inside(fx, fy) {
				continue
			}
			c := body
			// The notch: a bar hanging from the top edge, rounded below.
			nl, nr, nb := s*0.30, s*0.70, s*0.30
			if fx >= nl && fx <= nr && fy <= nb {
				r := s * 0.08
				if fy <= nb-r || inCircle(fx, fy, clamp(fx, nl+r, nr-r), nb-r, r) {
					c = notch
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return encode(img)
}

func inCircle(x, y, cx, cy, r float64) bool {
	return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// backgroundPNG draws the window's backdrop: a light field and an arrow from
// the application towards the Applications folder.
func backgroundPNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, windowW, windowH))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: 0xf2, G: 0xf3, B: 0xf6, A: 0xff}), image.Point{}, draw.Src)
	ink := color.RGBA{R: 0x9a, G: 0xa3, B: 0xb5, A: 0xff}
	// The shaft, between the two icons.
	for y := appY - 3; y <= appY+3; y++ {
		for x := appX + 90; x < linkX-100; x++ {
			img.SetRGBA(x, y, ink)
		}
	}
	// The head: a triangle whose tip points at the Applications icon.
	tipX := linkX - 70
	for dx := 0; dx <= 26; dx++ {
		half := 26 - dx
		for y := appY - half; y <= appY+half; y++ {
			img.SetRGBA(tipX-dx, y, ink)
		}
	}
	return encode(img)
}

package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"testing"
)

func referenceARGB32(c color.Color) ARGB32 {
	switch c := c.(type) {
	case ARGB32:
		return c
	case color.NRGBA:
		if c.A == 0 {
			return 0
		}
		return ARGB32(uint32(c.A)<<24 | uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B))
	case color.NRGBA64:
		if c.A == 0 {
			return 0
		}
		return ARGB32((uint32(c.A)/257)<<24 | (uint32(c.R)/257)<<16 | (uint32(c.G)/257)<<8 | (uint32(c.B) / 257))
	}
	r, g, b, a := c.RGBA()
	if a == 0 {
		return 0
	}
	r = (r * 0xFF / a) << 16
	g = (g * 0xFF / a) << 8
	b = b * 0xFF / a
	a = (a * 0xFF / 0xFFFF) << 24
	return ARGB32(r | g | b | a)
}

func referenceToPixmap(img image.Image) Pixmap {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	dst := Pixmap{
		Width:  w,
		Height: h,
		Data:   make([]byte, 4*w*h),
	}
	for y := range h {
		for x := range w {
			c := referenceARGB32(img.At(bounds.Min.X+x, bounds.Min.Y+y))
			binary.BigEndian.PutUint32(dst.Data[4*(y*w+x):], uint32(c))
		}
	}
	return dst
}

func TestInvAlphaExact(t *testing.T) {
	for a := uint32(1); a < 255; a++ {
		for c := uint32(0); c <= a; c++ {
			got := (c * invAlpha[a]) >> 16
			want := (c * 0xFF) / a
			if got != want {
				t.Fatalf("a=%d c=%d: invAlpha gave %d, want %d", a, c, got, want)
			}
		}
	}
}

func TestARGB32RGBAExact(t *testing.T) {
	samples := []uint32{0x00000000, 0x00123456, 0x01FF8040, 0x7F804020, 0x80FFFFFF, 0xFE123456, 0xFF000000, 0xFFFFFFFF}
	for _, n := range samples {
		c := ARGB32(n)
		r, g, b, a := c.RGBA()
		wa := (n >> 24) * 0xFFFF / 0xFF
		wr := (n >> 16 & 0xFF) * wa / 0xFF
		wg := (n >> 8 & 0xFF) * wa / 0xFF
		wb := (n & 0xFF) * wa / 0xFF
		if r != wr || g != wg || b != wb || a != wa {
			t.Fatalf("ARGB32(%#08x).RGBA() = (%d,%d,%d,%d), want (%d,%d,%d,%d)", n, r, g, b, a, wr, wg, wb, wa)
		}
	}
}

func TestToPixmapExactAllFormats(t *testing.T) {
	nrgba := makeTestNRGBA(23, 19)
	rgba := makeTestRGBA(23, 19)
	paletted := makeTestPaletted(23, 19)
	gray := makeTestGray(23, 19)

	nrgba64 := image.NewNRGBA64(image.Rect(0, 0, 17, 13))
	for y := range 13 {
		for x := range 17 {
			nrgba64.SetNRGBA64(x, y, color.NRGBA64{
				R: uint16(x * 3800),
				G: uint16(y * 5000),
				B: uint16((x + y) * 2000),
				A: uint16((x * y * 400) % 65536),
			})
		}
	}

	rgba64 := image.NewRGBA64(image.Rect(0, 0, 17, 13))
	for y := range 13 {
		for x := range 17 {
			a := uint16((x*y*400)%65535 + 1)
			rgba64.SetRGBA64(x, y, color.RGBA64{
				R: uint16(uint32(x*3800) * uint32(a) / 65535),
				G: uint16(uint32(y*5000) * uint32(a) / 65535),
				B: uint16(uint32((x+y)*2000) * uint32(a) / 65535),
				A: a,
			})
		}
	}

	gray16 := image.NewGray16(image.Rect(0, 0, 17, 13))
	for y := range 13 {
		for x := range 17 {
			gray16.SetGray16(x, y, color.Gray16{Y: uint16((x*13 + y*29) * 100)})
		}
	}

	alpha := image.NewAlpha(image.Rect(0, 0, 17, 13))
	for y := range 13 {
		for x := range 17 {
			alpha.SetAlpha(x, y, color.Alpha{A: uint8((x * y * 7) % 256)})
		}
	}

	cases := []struct {
		name string
		img  image.Image
	}{
		{"NRGBA", nrgba},
		{"NRGBA_SubImage", nrgba.SubImage(image.Rect(3, 4, 15, 14))},
		{"RGBA", rgba},
		{"RGBA_SubImage", rgba.SubImage(image.Rect(2, 5, 19, 17))},
		{"Paletted", paletted},
		{"Paletted_SubImage", paletted.SubImage(image.Rect(1, 2, 12, 11))},
		{"Gray", gray},
		{"Gray_SubImage", gray.SubImage(image.Rect(4, 3, 18, 16))},
		{"NRGBA64", nrgba64},
		{"RGBA64", rgba64},
		{"Gray16", gray16},
		{"Alpha", alpha},
		{"Custom", customImage{nrgba}},
		{"Empty", image.NewNRGBA(image.Rect(0, 0, 0, 0))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ToPixmap(tc.img)
			want := referenceToPixmap(tc.img)
			if got.Width != want.Width || got.Height != want.Height {
				t.Fatalf("size = %dx%d, want %dx%d", got.Width, got.Height, want.Width, want.Height)
			}
			if !bytes.Equal(got.Data, want.Data) {
				for i := 0; i < len(got.Data); i += 4 {
					if !bytes.Equal(got.Data[i:i+4], want.Data[i:i+4]) {
						px := i / 4
						t.Fatalf("pixel (%d,%d): got %x, want %x", px%got.Width, px/got.Width, got.Data[i:i+4], want.Data[i:i+4])
					}
				}
			}
		})
	}
}

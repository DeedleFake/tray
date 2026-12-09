package tray

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"math/bits"
	"slices"
)

var _ draw.Image = (*Pixmap)(nil)

// invAlpha[a] = ceil(0xFF * 65536 / a) so that for all 1 <= a <= 254 and
// 0 <= c <= a, (uint32(c) * invAlpha[a]) >> 16 == (uint32(c) * 0xFF) / uint32(a).
var invAlpha = func() (t [256]uint32) {
	for a := uint32(1); a < 256; a++ {
		t[a] = ((0xFF << 16) + a - 1) / a
	}
	return t
}()

// Pixmap is the raw wire format of StatusNotifierItem icon data. The
// Data field is in a big endian [ARGB32] format. For convenience,
// Pixmap implements [draw.Image] to simplify conversion to and from
// other formats.
type Pixmap struct {
	Width, Height int
	Data          []byte
}

// ToPixmap converts an [image.Image] into a Pixmap. If an icon is
// being set to the same image more than once, it is more efficient to
// convert it to a Pixmap in advance using this function and then pass
// the result intead of the original image.Image.
func ToPixmap(img image.Image) Pixmap {
	switch p := img.(type) {
	case Pixmap:
		return p.Copy()
	case *Pixmap:
		return p.Copy()
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	dst := Pixmap{
		Width:  w,
		Height: h,
		Data:   make([]byte, 4*w*h),
	}
	if w <= 0 || h <= 0 {
		return dst
	}

	switch src := img.(type) {
	case *image.NRGBA:
		copyNRGBAToPixmap(dst.Data, src, bounds, w, h)
	case *image.RGBA:
		copyRGBAToPixmap(dst.Data, src, bounds, w, h)
	case *image.Paletted:
		copyPalettedToPixmap(dst.Data, src, bounds, w, h)
	case *image.Gray:
		copyGrayToPixmap(dst.Data, src, bounds, w, h)
	case *image.NRGBA64:
		copyNRGBA64ToPixmap(dst.Data, src, bounds, w, h)
	case *image.RGBA64:
		copyRGBA64ToPixmap(dst.Data, src, bounds, w, h)
	case *image.Gray16:
		copyGray16ToPixmap(dst.Data, src, bounds, w, h)
	case *image.Alpha:
		copyAlphaToPixmap(dst.Data, src, bounds, w, h)
	case *image.Uniform:
		fillPixmap(dst.Data, toARGB32(src.C))
	default:
		copyGenericToPixmap(dst.Data, img, bounds, w, h)
	}
	return dst
}

func copyNRGBAToPixmap(dst []byte, src *image.NRGBA, bounds image.Rectangle, w, h int) {
	rowBytes := w * 4
	srcBase := src.PixOffset(bounds.Min.X, bounds.Min.Y)
	for y := range h {
		srow := src.Pix[srcBase+y*src.Stride : srcBase+y*src.Stride+rowBytes]
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		for len(srow) >= 8 {
			p := binary.LittleEndian.Uint64(srow)
			// Rotate both 32-bit [R,G,B,A] pixels to [A,R,G,B] in parallel.
			r := ((p & 0x00FFFFFF00FFFFFF) << 8) | ((p >> 24) & 0x000000FF000000FF)
			// Zero any pixel whose alpha byte is 0.
			if r&0x000000FF == 0 {
				r &= 0xFFFFFFFF00000000
			}
			if r&0x000000FF00000000 == 0 {
				r &= 0x00000000FFFFFFFF
			}
			binary.LittleEndian.PutUint64(drow, r)
			srow = srow[8:]
			drow = drow[8:]
		}
		if len(srow) >= 4 {
			v := binary.LittleEndian.Uint32(srow)
			if v>>24 != 0 {
				binary.LittleEndian.PutUint32(drow, bits.RotateLeft32(v, 8))
			}
		}
	}
}

func copyRGBAToPixmap(dst []byte, src *image.RGBA, bounds image.Rectangle, w, h int) {
	rowBytes := w * 4
	srcBase := src.PixOffset(bounds.Min.X, bounds.Min.Y)
	for y := range h {
		srow := src.Pix[srcBase+y*src.Stride : srcBase+y*src.Stride+rowBytes]
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		for len(srow) >= 4 {
			v := binary.LittleEndian.Uint32(srow)
			a := v >> 24
			if a == 0xFF {
				binary.LittleEndian.PutUint32(drow, bits.RotateLeft32(v, 8))
			} else if a != 0 {
				inv := invAlpha[a]
				r := (min(v&0xFF, a) * inv) >> 16
				g := (min((v>>8)&0xFF, a) * inv) >> 16
				b := (min((v>>16)&0xFF, a) * inv) >> 16
				binary.LittleEndian.PutUint32(drow, a|(r<<8)|(g<<16)|(b<<24))
			}
			srow = srow[4:]
			drow = drow[4:]
		}
	}
}

func copyPalettedToPixmap(dst []byte, src *image.Paletted, bounds image.Rectangle, w, h int) {
	var lut [256]uint32
	for i, c := range src.Palette {
		if i >= len(lut) {
			break
		}
		lut[i] = bits.ReverseBytes32(uint32(toARGB32(c)))
	}
	rowBytes := w * 4
	srcBase := src.PixOffset(bounds.Min.X, bounds.Min.Y)
	for y := range h {
		srow := src.Pix[srcBase+y*src.Stride : srcBase+y*src.Stride+w]
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		for len(srow) >= 4 {
			binary.LittleEndian.PutUint64(drow, uint64(lut[srow[0]])|uint64(lut[srow[1]])<<32)
			binary.LittleEndian.PutUint64(drow[8:], uint64(lut[srow[2]])|uint64(lut[srow[3]])<<32)
			srow = srow[4:]
			drow = drow[16:]
		}
		for _, idx := range srow {
			binary.LittleEndian.PutUint32(drow, lut[idx])
			drow = drow[4:]
		}
	}
}

func copyGrayToPixmap(dst []byte, src *image.Gray, bounds image.Rectangle, w, h int) {
	rowBytes := w * 4
	srcBase := src.PixOffset(bounds.Min.X, bounds.Min.Y)
	for y := range h {
		srow := src.Pix[srcBase+y*src.Stride : srcBase+y*src.Stride+w]
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		for len(srow) >= 4 {
			p0 := uint64(0xFF | uint32(srow[0])*0x01010100)
			p1 := uint64(0xFF | uint32(srow[1])*0x01010100)
			p2 := uint64(0xFF | uint32(srow[2])*0x01010100)
			p3 := uint64(0xFF | uint32(srow[3])*0x01010100)
			binary.LittleEndian.PutUint64(drow, p0|p1<<32)
			binary.LittleEndian.PutUint64(drow[8:], p2|p3<<32)
			srow = srow[4:]
			drow = drow[16:]
		}
		for _, g := range srow {
			binary.LittleEndian.PutUint32(drow, 0xFF|uint32(g)*0x01010100)
			drow = drow[4:]
		}
	}
}

func copyNRGBA64ToPixmap(dst []byte, src *image.NRGBA64, bounds image.Rectangle, w, h int) {
	rowBytes := w * 4
	srcBase := src.PixOffset(bounds.Min.X, bounds.Min.Y)
	for y := range h {
		srow := src.Pix[srcBase+y*src.Stride : srcBase+y*src.Stride+w*8]
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		for len(srow) >= 8 {
			a := binary.BigEndian.Uint16(srow[6:])
			if a != 0 {
				drow[0] = uint8(uint32(a) / 257)
				drow[1] = uint8(uint32(binary.BigEndian.Uint16(srow[0:])) / 257)
				drow[2] = uint8(uint32(binary.BigEndian.Uint16(srow[2:])) / 257)
				drow[3] = uint8(uint32(binary.BigEndian.Uint16(srow[4:])) / 257)
			}
			srow = srow[8:]
			drow = drow[4:]
		}
	}
}

func copyRGBA64ToPixmap(dst []byte, src *image.RGBA64, bounds image.Rectangle, w, h int) {
	rowBytes := w * 4
	srcBase := src.PixOffset(bounds.Min.X, bounds.Min.Y)
	for y := range h {
		srow := src.Pix[srcBase+y*src.Stride : srcBase+y*src.Stride+w*8]
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		for len(srow) >= 8 {
			a := uint32(binary.BigEndian.Uint16(srow[6:]))
			if a != 0 {
				r := uint32(binary.BigEndian.Uint16(srow[0:]))
				g := uint32(binary.BigEndian.Uint16(srow[2:]))
				b := uint32(binary.BigEndian.Uint16(srow[4:]))
				drow[0] = uint8(a / 257)
				drow[1] = uint8(r * 0xFF / a)
				drow[2] = uint8(g * 0xFF / a)
				drow[3] = uint8(b * 0xFF / a)
			}
			srow = srow[8:]
			drow = drow[4:]
		}
	}
}

func copyGray16ToPixmap(dst []byte, src *image.Gray16, bounds image.Rectangle, w, h int) {
	rowBytes := w * 4
	srcBase := src.PixOffset(bounds.Min.X, bounds.Min.Y)
	for y := range h {
		srow := src.Pix[srcBase+y*src.Stride : srcBase+y*src.Stride+w*2]
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		for len(srow) >= 2 {
			g := uint32(binary.BigEndian.Uint16(srow)) / 257
			binary.LittleEndian.PutUint32(drow, 0xFF|g*0x01010100)
			srow = srow[2:]
			drow = drow[4:]
		}
	}
}

func copyAlphaToPixmap(dst []byte, src *image.Alpha, bounds image.Rectangle, w, h int) {
	rowBytes := w * 4
	srcBase := src.PixOffset(bounds.Min.X, bounds.Min.Y)
	for y := range h {
		srow := src.Pix[srcBase+y*src.Stride : srcBase+y*src.Stride+w]
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		for _, a := range srow {
			if a != 0 {
				binary.LittleEndian.PutUint32(drow, uint32(a)|0xFFFFFF00)
			}
			drow = drow[4:]
		}
	}
}

func fillPixmap(dst []byte, c ARGB32) {
	if c == 0 {
		return
	}
	le := bits.ReverseBytes32(uint32(c))
	le64 := uint64(le) | uint64(le)<<32
	for len(dst) >= 8 {
		binary.LittleEndian.PutUint64(dst, le64)
		dst = dst[8:]
	}
	if len(dst) >= 4 {
		binary.LittleEndian.PutUint32(dst, le)
	}
}

func copyGenericToPixmap(dst []byte, img image.Image, bounds image.Rectangle, w, h int) {
	minX, minY := bounds.Min.X, bounds.Min.Y
	rowBytes := w * 4

	if nrgba, ok := img.(interface{ NRGBAAt(x, y int) color.NRGBA }); ok {
		for y := range h {
			drow := dst[y*rowBytes : (y+1)*rowBytes]
			sy := minY + y
			for x := range w {
				c := nrgba.NRGBAAt(minX+x, sy)
				if c.A != 0 {
					drow[0] = c.A
					drow[1] = c.R
					drow[2] = c.G
					drow[3] = c.B
				}
				drow = drow[4:]
			}
		}
		return
	}

	if rgba64, ok := img.(image.RGBA64Image); ok {
		for y := range h {
			drow := dst[y*rowBytes : (y+1)*rowBytes]
			sy := minY + y
			for x := range w {
				c := rgba64.RGBA64At(minX+x, sy)
				if c.A != 0 {
					a := uint32(c.A)
					drow[0] = uint8(a / 257)
					drow[1] = uint8(uint32(c.R) * 0xFF / a)
					drow[2] = uint8(uint32(c.G) * 0xFF / a)
					drow[3] = uint8(uint32(c.B) * 0xFF / a)
				}
				drow = drow[4:]
			}
		}
		return
	}

	for y := range h {
		drow := dst[y*rowBytes : (y+1)*rowBytes]
		sy := minY + y
		for x := range w {
			binary.BigEndian.PutUint32(drow, uint32(toARGB32(img.At(minX+x, sy))))
			drow = drow[4:]
		}
	}
}

func (p Pixmap) slice(x, y int) []byte {
	i := 4 * ((y * p.Width) + x)
	return p.Data[i : i+4]
}

func (p Pixmap) ColorModel() color.Model {
	return ARGB32Model
}

func (p Pixmap) Bounds() image.Rectangle {
	return image.Rect(0, 0, p.Width, p.Height)
}

func (p Pixmap) At(x, y int) color.Color {
	s := p.slice(x, y)
	return ARGB32(binary.BigEndian.Uint32(s))
}

func (p *Pixmap) Set(x, y int, c color.Color) {
	s := p.slice(x, y)
	binary.BigEndian.PutUint32(s, uint32(toARGB32(c)))
}

// Copy returns a deep copy of p.
func (p Pixmap) Copy() Pixmap {
	p.Data = slices.Clone(p.Data)
	return p
}

// ARGB32 is the color.Color implementation used by [Pixmap].
type ARGB32 uint32

func (c ARGB32) RGBA() (r, g, b, a uint32) {
	n := uint32(c)
	a = n >> 24
	a |= a << 8
	r = (n >> 16 & 0xFF) * a / 0xFF
	g = (n >> 8 & 0xFF) * a / 0xFF
	b = (n & 0xFF) * a / 0xFF
	return
}

// ARGB32Model is the color.Model implementation used by [Pixmap].
var ARGB32Model color.Model = color.ModelFunc(argb32Model)

func argb32Model(c color.Color) color.Color {
	return toARGB32(c)
}

func toARGB32(c color.Color) ARGB32 {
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
	case color.RGBA:
		if c.A == 0 {
			return 0
		}
		if c.A == 0xFF {
			return ARGB32(0xFF000000 | uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B))
		}
		a := uint32(c.A)
		inv := invAlpha[a]
		r := (min(uint32(c.R), a) * inv) >> 16
		g := (min(uint32(c.G), a) * inv) >> 16
		b := (min(uint32(c.B), a) * inv) >> 16
		return ARGB32(a<<24 | r<<16 | g<<8 | b)
	case color.Gray:
		return ARGB32(0xFF000000 | uint32(c.Y)*0x010101)
	case color.Alpha:
		if c.A == 0 {
			return 0
		}
		return ARGB32(uint32(c.A)<<24 | 0x00FFFFFF)
	}

	r, g, b, a := c.RGBA()
	if a == 0 {
		return 0
	}

	r = (r * 0xFF / a) << 16
	g = (g * 0xFF / a) << 8
	b = b * 0xFF / a
	a = (a / 257) << 24
	return ARGB32(r | g | b | a)
}

func fromPixmaps(pixmaps []Pixmap) []image.Image {
	if len(pixmaps) == 0 {
		return []image.Image{}
	}
	images := make([]image.Image, len(pixmaps))
	for i, p := range pixmaps {
		images[i] = p
	}
	return images
}

func toPixmaps(images []image.Image) []Pixmap {
	if len(images) == 0 {
		return nil
	}
	pixmaps := make([]Pixmap, 0, len(images))
	for _, img := range images {
		if img != nil {
			pixmaps = append(pixmaps, ToPixmap(img))
		}
	}
	return pixmaps
}

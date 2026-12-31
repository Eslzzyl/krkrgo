package runtime

import (
	"image"

	"golang.org/x/image/math/fixed"
)

// styledFontFace supplies the embolden and oblique effects used by the
// FreeType renderer when the selected face has no explicit style variant.
type styledFontFace struct {
	FontFace
	bold   bool
	italic bool
}

func (f *styledFontFace) Glyph(dot fixed.Point26_6, r rune) (dr image.Rectangle, mask image.Image, maskp image.Point, advance fixed.Int26_6, ok bool) {
	dr, mask, maskp, advance, ok = f.FontFace.Glyph(dot, r)
	if !ok || mask == nil || (!f.bold && !f.italic) {
		return
	}
	bounds := mask.Bounds()
	slant := 0
	if f.italic && bounds.Dy() > 0 {
		slant = (bounds.Dy() + 3) / 4
	}
	extra := slant
	if f.bold {
		extra++
	}
	styled := image.NewAlpha(image.Rect(bounds.Min.X, bounds.Min.Y, bounds.Max.X+extra, bounds.Max.Y))
	for y := range bounds.Dy() {
		shift := 0
		if slant > 0 {
			shift = (bounds.Dy() - 1 - y) / 4
		}
		row := y*styled.Stride + shift
		for x := range bounds.Dx() {
			a := glyphMaskCoverage(mask, image.Pt(bounds.Min.X+x, bounds.Min.Y+y))
			i := row + x
			if a > styled.Pix[i] {
				styled.Pix[i] = a
			}
			if f.bold {
				styled.Pix[i+1] = a
			}
		}
	}
	mask = styled
	if slant > 0 || f.bold {
		dr.Max.X += slant + boolToInt(f.bold)
	}
	return
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

package room

import (
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Texto que ensucia el chat: letras "curseadas" (tapadas de acentos apilados o
// tachados) y carteles dibujados con líneas y bloques.

const (
	// Marcas seguidas sobre una letra. Ningún idioma en uso necesita más de 2 o
	// 3 una vez compuesto el texto; un emoji como 1️⃣ usa 2.
	maxMarkRun = 3
	// Marcas latinas sueltas en todo el mensaje, si además son muchas para sus
	// letras. El castellano no deja ninguna (é y ñ se componen); el guaraní, la
	// de g̃.
	maxLooseMarks = 3
	// Dibujo: alcanza para ┻━┻ y emoticones parecidos, no para un cartel.
	maxDrawing = 12
)

var latinMarks = &unicode.RangeTable{R16: []unicode.Range16{
	{Lo: 0x0300, Hi: 0x036F, Stride: 1},
	{Lo: 0x1AB0, Hi: 0x1AFF, Stride: 1},
	{Lo: 0x1DC0, Hi: 0x1DFF, Stride: 1},
	{Lo: 0x20D0, Hi: 0x20DF, Stride: 1}, // sin 20E3, la tecla de 1️⃣
	{Lo: 0xFE20, Hi: 0xFE2F, Stride: 1},
}}

var drawing = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x2500, Hi: 0x259F, Stride: 1}, // líneas y bloques
		{Lo: 0x2800, Hi: 0x28FF, Stride: 1}, // braille, usado para dibujar
	},
	R32: []unicode.Range32{{Lo: 0x1FB00, Hi: 0x1FBFF, Stride: 1}},
}

// messyText dice si el mensaje es texto curseado o un cartel de bloques.
func messyText(s string) bool {
	run, loose, draw, letters := 0, 0, 0, 0
	for _, c := range norm.NFC.String(s) {
		switch {
		case unicode.In(c, unicode.Mn, unicode.Me):
			if run++; run > maxMarkRun {
				return true
			}
			if unicode.Is(latinMarks, c) {
				loose++
			}
			continue
		case unicode.Is(unicode.Cf, c):
			continue // invisibles: no cortan la pila de marcas
		case unicode.Is(drawing, c):
			draw++
		case unicode.IsLetter(c):
			letters++
		}
		run = 0
	}
	return draw > maxDrawing || loose > maxLooseMarks && loose*4 > letters
}

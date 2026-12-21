package daily

import (
	"fmt"
	"math"
	"strings"
)

// Pixel-Art: 12x12 Bilder als Text. '.' ist durchsichtig, alle anderen Zeichen stehen in palette.
// Sie dienen als Sprites in der 3D-Ansicht und (mit Aura) als Porträts im Seitenpanel.

const sprSize = 12

var palette = map[byte]rgb{
	'K': {24, 20, 32}, 'W': {236, 230, 212}, 'w': {190, 184, 168},
	'R': {210, 50, 50}, 'r': {140, 30, 40}, 'Y': {255, 215, 90}, 'E': {255, 235, 90},
	'G': {90, 170, 80}, 'g': {50, 110, 60}, 'B': {150, 100, 60}, 'b': {95, 62, 40},
	'S': {150, 150, 168}, 's': {90, 90, 110}, 'P': {150, 90, 190}, 'p': {96, 56, 130},
	'F': {232, 186, 146}, 'f': {190, 140, 110}, 'C': {110, 210, 235}, 'O': {235, 140, 60},
	'M': {255, 90, 200}, 'm': {150, 40, 120}, 'N': {50, 70, 140},
}

// leuchtende Pixel werden nicht vom Fackellicht abgedunkelt
func emissive(c byte) bool { return c == 'E' || c == 'Y' || c == 'C' }

// Reihenfolge wie kinds (Ratte … Troll); zuletzt der Held.
const heroSprite = 12

var pix = [13][sprSize]string{
	{ // Ratte
		"............",
		"............",
		"............",
		"..KK....KK..",
		".KFFK..KFFK.",
		".KSSKKKKSSK.",
		"..KSSSSSSK..",
		"..KSRSSRSK..",
		"..KSSKKSSK..",
		"...KSSSSK...",
		"..KSSSSSSK..",
		".KKKK..KKKKF",
	},
	{ // Fledermaus (schwebt: unten frei)
		"............",
		"K...K..K...K",
		"KK..KPPK..KK",
		"KPK.KPPK.KPK",
		"KPPKKEEKKPPK",
		"KPPPKPPKPPPK",
		"KPPKKWWKKPPK",
		"..KK.KKKK.KK",
		"...K......K.",
		"............",
		"............",
		"............",
	},
	{ // Kobold
		"..Y......Y..",
		"..KY....YK..",
		"...KGGGGK...",
		"..KGGGGGGK..",
		"..KGEGGEGK..",
		"..KGGGGGGK..",
		"...KGWWGK...",
		"..KKbbbbKK..",
		".KGKbBBbKGK.",
		".KGKbbbbKGK.",
		"...KgKKgK...",
		"..KKK..KKK..",
	},
	{ // Skelett
		"...KKKKKK...",
		"..KWWWWWWK..",
		"..KWKWWKWK..",
		"..KWWWWWWK..",
		"...KWKKWK...",
		"...KKWWKK...",
		"..KWwKKwWK..",
		".KWKWwwWKWK.",
		"..KWwKKwWK..",
		"...KWKKWK...",
		"..KWK..KWK..",
		".KKK....KKK.",
	},
	{ // Ork
		"...KKKKKK...",
		"..KSSSSSSK..",
		"..KGGGGGGK..",
		"..KGRGGRGK..",
		"..KGGGGGGK..",
		"..KGWGGWGK..",
		".KKKbbbbKKK.",
		"KGGKbBBbKGGK",
		"KGGKbbbbKGGK",
		".KKKbBBbKKK.",
		"...KsKKsK...",
		"..KKKK.KKKK.",
	},
	{ // Wächter
		"M..........M",
		"KM..KKKK..MK",
		".KMKMMMMKMK.",
		"..KMEMMEMK..",
		"..KMMmmMMK..",
		"KKKKMMMMKKKK",
		"KMMKmYYmKMMK",
		"KMMKmYYmKMMK",
		"KmmKmmmmKmmK",
		".KKKmmmmKKK.",
		"..KMmKKmMK..",
		".KKKKK.KKKKK",
	},
	{ // Spinne
		"............",
		"K..K....K..K",
		".K.KKKKKK.K.",
		"..KKppppKK..",
		"KKKpRppRpKKK",
		"..KppppppK..",
		"KKKKpppppKKK",
		"K.KpPppPpK.K",
		"..KppppppK..",
		"K..KppppK..K",
		".K..KKKK..K.",
		"K..........K",
	},
	{ // Schleim
		"............",
		"............",
		"............",
		"....KKKK....",
		"...KGGGGK...",
		"..KGGGGGGK..",
		".KGGEGGEGGK.",
		".KGGGKKGGGK.",
		"KGGgGGGGgGGK",
		"KGGGGGGGGGGK",
		".KgGGGGGGgK.",
		"..KKKKKKKK..",
	},
	{ // Geist
		"...KKKKKK...",
		"..KWWWWWWK..",
		".KWWWWWWWWK.",
		".KWCCWWCCWK.",
		".KWWWWWWWWK.",
		"KWWWKKKKWWWK",
		"KWWWWKKWWWWK",
		".KWWWWWWWWK.",
		".KWwWWWWwWK.",
		"..KWKWWKWK..",
		"...K.KK.K...",
		"............",
	},
	{ // Zombie
		"...KKKKKK...",
		"..KggggggK..",
		"..KgEggEgK..",
		"..KggKKggK..",
		"...KgrrgK...",
		"KggKKbbKKggK",
		"KgKbBbbBbKgK",
		".KKbbBBbbKK.",
		"...KbbbbK...",
		"...KgKKgK...",
		"..KgK..KgK..",
		".KKK....KKK.",
	},
	{ // Dunkelmagier
		"....KKKK..CC",
		"...KppppK.CC",
		"..KppppppK.K",
		"..KKEKKEKK.K",
		"..KppKKppK.K",
		".KpppppppKbK",
		".KpPpppPppKb",
		"KppppppppKKb",
		"KpPppppPpK.b",
		"KppppppppK.b",
		"KpppppppppKb",
		"KKKKKKKKKK.K",
	},
	{ // Troll
		"...KKKKKK...",
		"..KGGGGGGK..",
		".KGGGGGGGGK.",
		".KGGEGGEGGK.",
		".KGGGGGGGGK.",
		".KGWGKKGWGK.",
		"KGKGGGGGGKGK",
		"KGGKGggGKGGK",
		"KGGKGGGGKGGK",
		".KKKggggKKK.",
		"..KGGKKGGK..",
		".KKKK..KKKK.",
	},
	{ // Held
		"....KKKK....",
		"...KSSSSK...",
		"...KsWWsK...",
		"...KSSSSK...",
		"..KKNNNNKK.C",
		".KFKNRRNKFKC",
		".KFKNNNNKFKC",
		"..KKNNNNKKYC",
		"...KBBBBK.K.",
		"...KNKKNK...",
		"..KNNK.KNNK.",
		"..KKKK.KKKK.",
	},
}

// Auren der Porträts (Leuchten hinter dem Bild)
var auras = [13]rgb{
	{150, 130, 115}, {150, 90, 190}, {90, 170, 80}, {236, 230, 212}, {120, 160, 70}, {255, 90, 200},
	{140, 60, 170}, {80, 200, 100}, {150, 210, 235}, {90, 130, 70}, {150, 90, 190}, {110, 150, 90}, {230, 190, 110},
}

// sample liefert die Farbe von Sprite i an (u,v) in -1..1; ok=false = durchsichtig. l ist das Licht (0..1+).
func sample(i int, u, v, l float64) (rgb, bool) {
	cx := min(max(int((u+1)/2*sprSize), 0), sprSize-1)
	cy := min(max(int((v+1)/2*sprSize), 0), sprSize-1)
	ch := pix[i][cy][cx]
	if ch == '.' {
		return rgb{}, false
	}
	if emissive(ch) {
		return palette[ch], true
	}
	return dim3(palette[ch], l), true
}

// emitRows macht aus Pixelzeilen (je zwei übereinander) Terminalzeilen mit "▀".
func emitRows(px [][]rgb) []string {
	out := make([]string, 0, len(px)/2)
	for r := 0; r+1 < len(px); r += 2 {
		var b strings.Builder
		var last [2]rgb
		for x := range px[r] {
			t, bt := px[r][x], px[r+1][x]
			if x == 0 || last != [2]rgb{t, bt} {
				fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm", c8(t.r), c8(t.g), c8(t.b), c8(bt.r), c8(bt.g), c8(bt.b))
				last = [2]rgb{t, bt}
			}
			b.WriteString("▀")
		}
		b.WriteString("\x1b[0m")
		out = append(out, b.String())
	}
	return out
}

// portrait zeichnet Sprite i mittig vor einem Aura-Leuchten: 24 Spalten x 6 Zeilen.
func portrait(i int, flash bool) []string {
	const w, h = 24, 12
	px := make([][]rgb, h)
	dark := rgb{14, 12, 22}
	for y := range h {
		px[y] = make([]rgb, w)
		for x := range w {
			d := math.Hypot((float64(x)-11.5)/12, (float64(y)-5.5)/6)
			px[y][x] = mix(dim3(auras[i], 0.5), dark, clamp01(d*1.1))
			if x >= 6 && x < 6+sprSize {
				if c, ok := sample(i, (float64(x-6)+0.5)/sprSize*2-1, (float64(y)+0.5)/sprSize*2-1, 1.0); ok {
					if flash {
						c = mix(c, rgb{255, 255, 255}, 0.6)
					}
					px[y][x] = c
				}
			}
		}
	}
	return emitRows(px)
}

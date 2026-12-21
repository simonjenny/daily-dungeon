package daily

import "math"

// Deko für die 3D-Ansicht: rein kosmetisch, aus Tag, Ebene und Position abgeleitet
// (kein Spiel-RNG, kein Zustand). Alle sehen am selben Tag dieselbe Einrichtung.

func (g *Game) hash(x, y, salt int) uint32 {
	h := uint32(2166136261)
	for _, c := range []byte(g.Day) {
		h = (h ^ uint32(c)) * 16777619
	}
	for _, v := range [...]int{g.Floor, x, y, salt} {
		h = (h ^ uint32(v+1000)) * 16777619
		h ^= h >> 15
	}
	return h
}

// Wanddeko-Arten.
const (
	wdNone = iota
	wdTorch
	wdBanner
	wdMoss
)

func (g *Game) wallDecor(x, y int) int {
	switch h := g.hash(x, y, 1) % 14; {
	case h < 2:
		return wdTorch
	case h == 2:
		return wdBanner
	case h < 5:
		return wdMoss
	}
	return wdNone
}

// wallShade färbt ein Wandpixel. u: 0..1 entlang der Wand, v: 0..1 von oben nach unten.
// near: Helligkeit durch Entfernung (0..1), t: Animationstakt.
func (g *Game) wallShade(c rgb, mx, my int, u, v float64, t int, near float64) rgb {
	// Backsteine: Reihen von 0.25 Höhe, versetzt, jeder Stein mit eigener Helligkeit
	row := int(v * 4)
	off := 0.0
	if row%2 == 1 {
		off = 0.17
	}
	col := int((u + off) * 3)
	c = dim3(c, 0.88+0.12*float64(g.hash(mx*7+col, my*5+row, 2)%5)/4)
	// Körnung: feine Punkte im Stein, an die Wand gebunden (flackern nicht beim Gehen)
	if n := g.hash(mx*31+int(u*28), my*17+int(v*14), 5) % 7; n == 0 {
		c = dim3(c, 0.82)
	} else if n == 1 {
		c = dim3(c, 1.08)
	}
	// Risse: gezackte dunkle Linie, bei etwa jeder fünften Wand, manchmal mit Abzweigung
	if h := g.hash(mx, my, 6); h%5 == 0 {
		ph := float64(h>>8%100) / 10
		line := 0.25 + 0.5*float64(h>>16%100)/100 + 0.09*math.Sin(v*17+ph) + 0.05*math.Sin(v*41+ph*2)
		d := math.Abs(u - line)
		if d < 0.02 && v > 0.05 && v < 0.95 {
			return dim3(c, 0.35)
		}
		if h>>4%2 == 0 && v > 0.45 && v < 0.8 && math.Abs(u-line-(v-0.45)*0.6) < 0.016 { // Abzweigung
			return dim3(c, 0.4)
		}
	}
	switch g.wallDecor(mx, my) {
	case wdTorch:
		flick := 0.75 + 0.25*math.Sin(float64(t)*0.9+float64(mx+my))
		// Warmes Licht auf der Wand rund um die Fackel
		glow := clamp01(1-math.Hypot((u-0.5)*1.4, (v-0.38)*2.2)) * flick
		c = mix(c, rgb{255, 150, 50}, glow*0.65)
		if math.Abs(u-0.5) < 0.025 && v > 0.42 && v < 0.55 { // Halterung
			return rgb{60, 45, 35}
		}
		if math.Abs(u-0.5) < 0.05+0.02*flick && v > 0.26 && v < 0.42 { // Flamme
			f := (0.42 - v) / 0.16
			return mix(rgb{255, 120, 30}, rgb{255, 235, 150}, 1-f*flick)
		}
	case wdBanner:
		if u > 0.3 && u < 0.7 && v > 0.12 && v < 0.72 {
			edge := u < 0.34 || u > 0.66 || v < 0.16
			switch {
			case edge:
				return dim3(rgb{210, 170, 60}, 0.4+0.6*near)
			case math.Abs(u-0.5) < 0.05 && v > 0.3 && v < 0.55: // Emblem
				return dim3(rgb{225, 195, 90}, 0.4+0.6*near)
			}
			return dim3(rgb{140, 28, 36}, 0.35+0.65*near)
		}
	case wdMoss:
		if v > 0.55 && float64(g.hash(mx, my, 3)%100)/100*0.35+0.55+0.2*math.Sin(u*9) < v {
			return mix(c, rgb{50, 95, 45}, 0.6)
		}
	}
	return c
}

// Bodenprops: Fass, Kiste, Knochen.
const (
	prBarrel = iota
	prCrate
	prBones
)

var propNames = [...]string{"Das Fass", "Die Kiste", "Der Knochenhaufen"}

// propAt liefert die Prop-Art auf einem Bodenfeld (ok=false: keine).
func (g *Game) propAt(x, y int) (kind int, ok bool) {
	h := g.hash(x, y, 4)
	if g.Lvl.Tiles[y][x] != '.' || h%10 != 0 {
		return 0, false
	}
	return int(h/10) % 3, true
}

func (s sprite) propShade(u, v, l float64) (rgb, bool) {
	switch s.idx {
	case prBarrel:
		if math.Abs(u) > 0.75-0.1*v*v {
			return rgb{}, false
		}
		c := rgb{110, 72, 40}
		if math.Mod(v*2.5+10, 1) < 0.12 { // Reifen
			c = rgb{70, 70, 78}
		}
		return dim3(c, l), true
	case prCrate:
		if math.Abs(u) > 0.8 || v < -0.2 {
			return rgb{}, false
		}
		c := rgb{128, 96, 55}
		if math.Abs(u) > 0.7 || math.Abs(v-0.4) < 0.08 || math.Abs(math.Abs(u)-(v+0.2)*0.9) < 0.1 {
			c = rgb{82, 60, 34}
		}
		return dim3(c, l), true
	case prBones:
		if v < 0.3 {
			return rgb{}, false
		}
		if v < 0.7 && (u+0.25)*(u+0.25)+(v-0.55)*(v-0.55)*3 < 0.09 { // Schädel
			return dim3(rgb{225, 220, 200}, l), true
		}
		if math.Abs(u) < 0.9 && math.Mod(math.Abs(u)*3+v*2, 1.1) < 0.45 {
			return dim3(rgb{200, 195, 175}, l), true
		}
	}
	return rgb{}, false
}

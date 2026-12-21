package daily

import "math"

// Waffe in der Ego-Ansicht: Idle-Wippen, Schlag als Bogen mit Nachleuchten.
// Das Aussehen hängt von der Waffenstufe ab (g.P.Sword = Anzahl gefundener Schwerter).

const swingTicks = 5

// weapon beschreibt Klinge, Griff und Leuchten einer Stufe.
type weaponLook struct {
	blade, edge, guard rgb
	length, width      float64 // Anteil der Bildhöhe / Breite in Pixeln pro Höhe
	glow               rgb
	glows              bool
}

func lookFor(level int) weaponLook {
	switch {
	case level <= 0: // rostiger Dolch
		return weaponLook{blade: rgb{140, 128, 118}, edge: rgb{190, 180, 170}, guard: rgb{90, 60, 40}, length: 0.34, width: 0.022}
	case level <= 2:
		return weaponLook{blade: rgb{185, 192, 205}, edge: rgb{235, 240, 250}, guard: rgb{150, 110, 50}, length: 0.46, width: 0.03}
	case level <= 4:
		return weaponLook{blade: rgb{200, 210, 232}, edge: rgb{250, 252, 255}, guard: rgb{230, 180, 60}, length: 0.55, width: 0.036}
	}
	return weaponLook{blade: rgb{150, 225, 255}, edge: rgb{235, 255, 255}, guard: rgb{255, 215, 90}, length: 0.6, width: 0.04,
		glow: rgb{80, 200, 255}, glows: true}
}

// drawWeapon zeichnet die Waffe unten rechts über das Bild.
func (md *model) drawWeapon(buf [][]rgb, pw, ph int) {
	if md.g.Over {
		return
	}
	lk := lookFor(md.g.P.Sword)
	px, py := float64(pw)*0.78, float64(ph)*1.02 // Handgelenk (knapp unter dem Bildrand)
	idle := 0.32 + 0.03*math.Sin(float64(md.t)*0.5)
	if md.swing == 0 {
		lk.draw(buf, pw, ph, px, py+2*math.Sin(float64(md.t)*0.5), idle, 1, md.t)
		return
	}
	// Schlag: von hoch rechts (-0.9) über die Mitte bis tief links (1.3), mit Ausholen
	p := 1 - float64(md.swing)/float64(swingTicks) // 0..<1
	ease := p * p * (3 - 2*p)
	a := -0.9 + 2.2*ease
	for i := 3; i >= 1; i-- { // Nachleuchten: frühere Winkel, blasser
		lk.draw(buf, pw, ph, px, py, a-0.22*float64(i), 0.18/float64(i), md.t)
	}
	lk.draw(buf, pw, ph, px, py, a, 1, md.t)
}

// draw zeichnet die Waffe als gekippte Linie von (px,py) im Winkel a (0 = senkrecht nach oben, positiv = nach links).
func (lk weaponLook) draw(buf [][]rgb, pw, ph int, px, py, a, alpha float64, t int) {
	length := lk.length * float64(ph)
	dx, dy := -math.Sin(a), -math.Cos(a)
	nx, ny := -dy, dx // Normale
	set := func(x, y float64, c rgb, al float64) {
		ix, iy := int(x), int(y)
		if ix >= 0 && iy >= 0 && ix < pw && iy < ph {
			buf[iy][ix] = mix(buf[iy][ix], c, al*alpha)
		}
	}
	hw := lk.width * float64(ph)
	for s := 0.0; s < length*1.15; s += 0.5 {
		cx, cy := px+dx*s, py+dy*s
		f := s / length
		switch {
		case f < 0.12: // Griff
			for w := -hw * 0.45; w <= hw*0.45; w += 0.5 {
				set(cx+nx*w, cy+ny*w, rgb{80, 52, 34}, 1)
			}
		case f < 0.17: // Parierstange
			for w := -hw * 1.9; w <= hw*1.9; w += 0.5 {
				set(cx+nx*w, cy+ny*w, lk.guard, 1)
			}
		case f <= 1.0:
			w0 := hw * (1 - 0.7*math.Max(0, (f-0.8)/0.2)) // Spitze verjüngt
			if lk.glows {
				gl := 0.22 + 0.1*math.Sin(float64(t)*0.6+f*6)
				for w := -w0 * 2.2; w <= w0*2.2; w += 1 {
					set(cx+nx*w, cy+ny*w, lk.glow, gl)
				}
			}
			for w := -w0; w <= w0; w += 0.5 {
				c := lk.blade
				if w > w0*0.3 {
					c = lk.edge // helle Schneide auf einer Seite
				} else if w < -w0*0.6 {
					c = dim3(lk.blade, 0.7)
				}
				set(cx+nx*w, cy+ny*w, c, 1)
			}
		}
	}
}

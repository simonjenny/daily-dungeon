package daily

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Pseudo-3D: Raycaster (DDA) in Halbblöcken. Jede Terminalzelle zeigt mit "▀" zwei Pixel
// übereinander (Vordergrund oben, Hintergrund unten). Blickrichtung: nur die vier Himmelsrichtungen.
// ponytail: Drehen ist sofort (kein sanftes Schwenken); Sprites sind einfache Formen, keine Texturen.

const ()

// Blickrichtungen: 0 Nord, 1 Ost, 2 Süd, 3 West.
var faceDX = [4]int{0, 1, 0, -1}
var faceDY = [4]int{-1, 0, 1, 0}
var faceName = [4]string{"Nord", "Ost", "Süd", "West"}

// Steinpalette der 3D-Ansicht: fast neutral, damit sie auch in 256 Farben sauber auf Grautöne fällt.
var (
	wall3Far, wall3Near   = rgb{12, 12, 16}, rgb{150, 142, 128}
	floor3Far, floor3Near = rgb{10, 10, 13}, rgb{86, 80, 72}
	ceil3Far, ceil3Near   = rgb{8, 8, 11}, rgb{44, 42, 46}
)

type sprite struct {
	pos   Pos
	kind  byte // 'm' Monster, 'i' Gegenstand, 'g' Grab, '>' Treppe
	c     rgb
	size  float64
	flash bool
	idx   int // Pixel-Art-Sprite (Monsterart)
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func dim3(c rgb, f float64) rgb { return rgb{c.r * f, c.g * f, c.b * f} }

// view3D zeichnet die Ego-Perspektive als H Zeilen à W Spalten.
func (md *model) view3D() string {
	g := md.g
	pw, rows := md.viewDims()
	ph := 2 * rows // zwei Pixel pro Zeile
	buf := make([][]rgb, ph)
	for y := range buf {
		buf[y] = make([]rgb, pw)
	}
	zbuf := make([]float64, pw)

	dx, dy := float64(faceDX[md.face]), float64(faceDY[md.face])
	// Sichtfeld wächst mit dem Seitenverhältnis, damit breite Fenster nicht verzerren
	fov := 0.66 * math.Min(math.Max(float64(pw)/float64(ph)/(float64(W)/float64(2*H)), 0.8), 2.2)
	plx, ply := -dy*fov, dx*fov
	ox, oy := float64(g.P.Pos.X)+0.5, float64(g.P.Pos.Y)+0.5
	flick := 0.6*math.Sin(float64(md.t)*0.7) + 0.3*math.Sin(float64(md.t)*1.9)
	reach := float64(viewRadius) + 1 + flick
	lit := func(dist float64) float64 { l := clamp01(1 - dist/reach); return l * l }

	for x := range pw {
		cam := 2*float64(x)/float64(pw) - 1
		rx, ry := dx+plx*cam, dy+ply*cam
		mx, my := g.P.Pos.X, g.P.Pos.Y
		ddx, ddy := math.Abs(1/nz(rx)), math.Abs(1/nz(ry))
		var sx, sy int
		var sdx, sdy float64
		if rx < 0 {
			sx, sdx = -1, (ox-float64(mx))*ddx
		} else {
			sx, sdx = 1, (float64(mx)+1-ox)*ddx
		}
		if ry < 0 {
			sy, sdy = -1, (oy-float64(my))*ddy
		} else {
			sy, sdy = 1, (float64(my)+1-oy)*ddy
		}
		side := 0
		for range W + H {
			if sdx < sdy {
				sdx += ddx
				mx += sx
				side = 0
			} else {
				sdy += ddy
				my += sy
				side = 1
			}
			if mx < 0 || my < 0 || mx >= W || my >= H || g.Lvl.Tiles[my][mx] == '#' {
				break
			}
		}
		var perp, wallX float64
		if side == 0 {
			perp = sdx - ddx
			wallX = oy + perp*ry
		} else {
			perp = sdy - ddy
			wallX = ox + perp*rx
		}
		perp = math.Max(perp, 0.05)
		wallX -= math.Floor(wallX)
		zbuf[x] = perp

		lineH := int(float64(ph) / perp)
		top := ph/2 - lineH/2
		for y := range ph {
			switch {
			case y >= top && y < top+lineH:
				l := lit(perp)
				if g.wallDecor(mx, my) == wdTorch {
					l = math.Max(l, 0.4) // Fackeln sieht man weit
				}
				c := mix(wall3Far, wall3Near, l)
				if side == 1 {
					c = dim3(c, 0.78)
				}
				ty := float64(y-top) / float64(max(lineH, 1))
				if math.Mod(wallX*3, 1) < 0.07 || math.Mod(ty*4, 1) < 0.09 { // Fugen
					c = dim3(c, 0.7)
				}
				buf[y][x] = g.wallShade(c, mx, my, wallX, ty, md.t, l)
			case y < ph/2: // Decke
				d := float64(ph) / 2 / math.Max(float64(ph/2-y), 0.5)
				buf[y][x] = mix(ceil3Far, ceil3Near, lit(d))
			default: // Boden
				d := float64(ph) / 2 / math.Max(float64(y-ph/2), 0.5)
				buf[y][x] = mix(floor3Far, floor3Near, lit(d))
			}
		}
	}

	// Sprites von hinten nach vorne
	var sp []sprite
	flashed := func(p Pos) bool { _, ok := md.fl.cells[p]; return ok && md.fl.ttl > 0 }
	for _, m := range g.Mon {
		if !g.Vis[m.Pos.Y][m.Pos.X] {
			continue
		}
		c := rgb{225, 70, 70}
		if m.Kind == bossKind {
			c = rgb{255, 90, 200}
		}
		sp = append(sp, sprite{pos: m.Pos, kind: 'm', c: c, size: 0.8, flash: flashed(m.Pos), idx: m.Kind})
	}
	for _, it := range g.Items {
		if g.Vis[it.Pos.Y][it.Pos.X] {
			sp = append(sp, sprite{pos: it.Pos, kind: 'i', c: itemColor(it.Kind), size: 0.25})
		}
	}
	for p, k := range g.Props {
		if g.Vis[p.Y][p.X] {
			sp = append(sp, sprite{pos: p, kind: 'p', idx: k, size: [...]float64{0.55, 0.45, 0.2}[k]})
		}
	}
	for _, gr := range g.Graves {
		if g.Vis[gr.Pos.Y][gr.Pos.X] {
			sp = append(sp, sprite{pos: gr.Pos, kind: 'g', c: rgb{190, 120, 230}, size: 0.45})
		}
	}
	if g.Lvl.HasStairs && g.Vis[g.Lvl.Stairs.Y][g.Lvl.Stairs.X] {
		sp = append(sp, sprite{pos: g.Lvl.Stairs, kind: '>', c: rgb{120, 225, 255}, size: 0.9})
	}
	dist := func(s sprite) float64 {
		return math.Hypot(float64(s.pos.X)+0.5-ox, float64(s.pos.Y)+0.5-oy)
	}
	sort.Slice(sp, func(i, j int) bool { return dist(sp[i]) > dist(sp[j]) })

	inv := 1 / (plx*dy - dx*ply)
	for _, s := range sp {
		rx, ry := float64(s.pos.X)+0.5-ox, float64(s.pos.Y)+0.5-oy
		tx := inv * (dy*rx - dx*ry)
		ty := inv * (-ply*rx + plx*ry)
		if ty < 0.3 {
			continue
		}
		cx := int(float64(pw) / 2 * (1 + tx/ty))
		full := float64(ph) / ty
		sh := max(int(full*s.size), 1)
		sw := max(int(float64(sh)*0.8), 1)
		bottom := ph/2 + int(full/2)
		l := 0.35 + 0.65*lit(ty)
		for x := cx - sw/2; x <= cx+sw/2; x++ {
			if x < 0 || x >= pw || ty >= zbuf[x] {
				continue
			}
			u := 2 * float64(x-cx) / float64(sw) // -1..1
			for y := bottom - sh; y < bottom; y++ {
				if y < 0 || y >= ph {
					continue
				}
				v := 2*float64(y-(bottom-sh))/float64(sh) - 1 // -1 oben .. 1 unten
				if c, ok := s.shade(u, v, sh, l); ok {
					buf[y][x] = c
				}
			}
		}
	}

	md.drawWeapon(buf, pw, ph)

	if md.fl.hurt && md.fl.ttl > 0 { // Treffer: roter Schleier
		for y := range ph {
			for x := range pw {
				buf[y][x] = mix(buf[y][x], rgb{200, 30, 30}, 0.3)
			}
		}
	}

	if !md.miniInPanel() {
		md.miniMap(buf, pw)
	}

	var b strings.Builder
	for r := range rows {
		var last [2]rgb
		first := true
		for x := range pw {
			t, bt := buf[2*r][x], buf[2*r+1][x]
			if first || last != [2]rgb{t, bt} {
				fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm", c8(t.r), c8(t.g), c8(t.b), c8(bt.r), c8(bt.g), c8(bt.b))
				last, first = [2]rgb{t, bt}, false
			}
			b.WriteString("▀")
		}
		b.WriteString("\x1b[0m\n")
	}
	return b.String()
}

func c8(v float64) int { return int(math.Max(0, math.Min(255, v))) }

// nz verhindert die Division durch 0 bei achsparallelen Strahlen.
func nz(v float64) float64 {
	if math.Abs(v) < 1e-9 {
		return 1e-9
	}
	return v
}

// shade liefert die Farbe des Sprites an (u,v) in -1..1, ok=false = durchsichtig.
func (s sprite) shade(u, v float64, sh int, l float64) (rgb, bool) {
	c := dim3(s.c, l)
	switch s.kind {
	case 'm':
		pc, ok := sample(s.idx, u, v, l)
		if ok && s.flash {
			pc = mix(pc, rgb{255, 245, 220}, 0.75)
		}
		return pc, ok
	case 'p':
		return s.propShade(u, v, l)
	case 'i':
		if u*u+v*v > 1 {
			return rgb{}, false
		}
		return dim3(s.c, 0.8+0.2*l), true // Gegenstände leuchten leicht
	case 'g':
		if math.Abs(u) > 0.7 || (v < -0.3 && u*u+(v+0.3)*(v+0.3)*2 > 0.5) {
			return rgb{}, false
		}
		return c, true
	case '>':
		if math.Abs(u) > 0.85 {
			return rgb{}, false
		}
		if math.Abs(u) > 0.65 || v < -0.8 { // Rahmen
			return s.c, true
		}
		return rgb{20, 50, 64}, true
	}
	return rgb{}, false
}

// miniColor: Farbe der Minikarte für Feld p; rel ist das Feld relativ zum Spieler (Blickrichtung).
func (md *model) miniColor(p, rel Pos) rgb {
	g := md.g
	c := rgb{6, 6, 9} // unbekannt
	if p.X >= 0 && p.Y >= 0 && p.X < W && p.Y < H && g.Seen[p.Y][p.X] {
		switch g.Lvl.Tiles[p.Y][p.X] {
		case '#':
			c = rgb{70, 68, 76}
		case '>':
			c = rgb{120, 225, 255}
		default:
			c = rgb{26, 26, 32}
		}
		if g.Vis[p.Y][p.X] {
			for _, m := range g.Mon {
				if m.Pos == p {
					c = rgb{225, 70, 70}
				}
			}
		}
	}
	if rel == (Pos{}) {
		c = rgb{255, 215, 90}
	}
	if rel.X == faceDX[md.face] && rel.Y == faceDY[md.face] {
		c = mix(c, rgb{255, 215, 90}, 0.5) // Blickrichtung
	}
	return c
}

// miniMap legt eine kleine Karte (25x9 Zellen) oben rechts über das Bild (nur ohne Sidebar-Karte).
func (md *model) miniMap(buf [][]rgb, pw int) {
	const rw, rh = 12, 4
	x0, y0 := pw-(2*rw+1)-1, 1
	for cy := -rh; cy <= rh; cy++ {
		for cx := -rw; cx <= rw; cx++ {
			c := md.miniColor(Pos{md.g.P.Pos.X + cx, md.g.P.Pos.Y + cy}, Pos{cx, cy})
			for dy := range 2 {
				buf[y0+2*(cy+rh)+dy][x0+cx+rw] = c
			}
		}
	}
}

// viewDims: Grösse der 3D-Ansicht (Spalten, Zeilen). Sie füllt das Fenster neben der Sidebar
// und unter der Kopfzeile aus, mit Obergrenzen, damit die Ausgabe pro Frame begrenzt bleibt.
func (md *model) viewDims() (cols, rows int) {
	cols, rows = md.w, H
	if md.w >= panelMinCols {
		cols -= panelWidth + 2
	}
	cols = min(max(cols, W), 200)
	if md.h > 0 {
		extra := 6 // Kopf, 3 Meldungen, Status, Hilfe
		if md.w >= panelMinCols {
			extra = 5 // im Panel stehen die Werte
		}
		rows = min(max(md.h-extra, H), 60)
	}
	return cols, rows
}

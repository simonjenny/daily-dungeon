package daily

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Darstellung der Karte: Truecolor, Fackellicht, Blitze. lipgloss reduziert die Farben
// automatisch auf das, was das Terminal kann (256/16/keine).

const (
	tickEvery = 120 * time.Millisecond
	idleTicks = 80 // ~10 s ohne Taste, dann ruht die Animation
	flashTTL  = 2  // Ticks, die ein Treffer-Blitz sichtbar bleibt
)

// tickMsg treibt Flackern und Blitze an. gen verhindert doppelte Tick-Ketten.
type tickMsg struct{ gen int }

func tick(gen int) tea.Cmd {
	return tea.Tick(tickEvery, func(time.Time) tea.Msg { return tickMsg{gen} })
}

type rgb struct{ r, g, b float64 }

func (c rgb) color() color.Color {
	return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", int(c.r), int(c.g), int(c.b)))
}

func mix(a, b rgb, t float64) rgb {
	return rgb{a.r + (b.r-a.r)*t, a.g + (b.g-a.g)*t, a.b + (b.b-a.b)*t}
}

func fg(c rgb) lipgloss.Style { return lipgloss.NewStyle().Foreground(c.color()) }

var (
	floorFar, floorNear = rgb{44, 52, 84}, rgb{222, 164, 86}
	wallFar, wallNear   = rgb{40, 44, 70}, rgb{170, 120, 74}
	memFloor, memWall   = rgb{36, 40, 60}, rgb{44, 48, 72}
)

// flash merkt kurz aufleuchtende Felder (Treffer '*', Tod 'x') und ob der Spieler getroffen wurde.
type flash struct {
	cells map[Pos]rune
	hurt  bool
	ttl   int
}

// light liefert 0..1: wie hell das Fackellicht an p ist. Das Flackern ändert den Radius leicht.
func (md *model) light(p Pos) float64 {
	pp := md.g.P.Pos
	d := math.Hypot(float64(p.X-pp.X), float64(p.Y-pp.Y)*2) / 2 // Zellen sind etwa doppelt so hoch wie breit
	r := float64(viewRadius) + 0.6*math.Sin(float64(md.t)*0.7) + 0.3*math.Sin(float64(md.t)*1.9)
	return math.Max(0, math.Min(1, 1-d/r))
}

func (md *model) mapView() string {
	g := md.g
	mon := map[Pos]Monster{}
	for _, m := range g.Mon {
		mon[m.Pos] = m
	}
	items := map[Pos]Item{}
	for _, it := range g.Items {
		items[it.Pos] = it
	}
	graves := map[Pos]bool{}
	for _, gr := range g.Graves {
		graves[gr.Pos] = true
	}
	var b strings.Builder
	for y := range H {
		for x := range W {
			p := Pos{x, y}
			t := g.Lvl.Tiles[y][x]
			if r, ok := md.fl.cells[p]; ok && md.fl.ttl > 0 {
				b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(rgb{255, 240, 200}.color()).Render(string(r)))
				continue
			}
			if p == g.P.Pos {
				st := lipgloss.NewStyle().Bold(true).Foreground(rgb{255, 255, 255}.color())
				if md.fl.hurt && md.fl.ttl > 0 {
					st = st.Background(rgb{190, 30, 30}.color())
				}
				b.WriteString(st.Render("@"))
				continue
			}
			if !g.Seen[y][x] {
				b.WriteByte(' ')
				continue
			}
			if !g.Vis[y][x] {
				// Erinnerung: nur Gelände, keine beweglichen Dinge
				if t == '#' {
					b.WriteString(fg(memWall).Render("▒"))
				} else {
					b.WriteString(fg(memFloor).Render("·"))
				}
				continue
			}
			l := md.light(p)
			if m, ok := mon[p]; ok {
				c := rgb{225, 70, 70}
				if m.Kind == bossKind {
					c = rgb{255, 90, 200}
				}
				b.WriteString(fg(c).Bold(true).Render(string(kinds[m.Kind].Glyph)))
			} else if it, ok := items[p]; ok {
				b.WriteString(fg(itemColor(it.Kind)).Bold(true).Render(string(it.Kind)))
			} else if k, ok := g.Props[p]; ok {
				b.WriteString(fg(rgb{170, 125, 70}).Render(string("0#%"[k])))
			} else if graves[p] {
				b.WriteString(fg(rgb{190, 120, 230}).Render("†"))
			} else if t == '#' {
				b.WriteString(fg(mix(wallFar, wallNear, l*l)).Render("▓"))
			} else if t == '>' {
				b.WriteString(fg(rgb{120, 225, 255}).Bold(true).Render(">"))
			} else {
				b.WriteString(fg(mix(floorFar, floorNear, l*l)).Render("·"))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func itemColor(k byte) rgb {
	switch k {
	case ItemGold:
		return rgb{255, 205, 60}
	case ItemPotion:
		return rgb{90, 225, 130}
	}
	return rgb{110, 210, 235}
}

// hpBar zeichnet die Lebensleiste, rot bis grün.
func hpBar(hp, maxHP int) string {
	const n = 12
	full := 0
	if maxHP > 0 {
		full = min(max((hp*n+maxHP-1)/maxHP, 0), n)
	}
	c := mix(rgb{225, 60, 60}, rgb{80, 220, 110}, float64(hp)/float64(max(maxHP, 1)))
	return fg(c).Render(strings.Repeat("█", full)) + fg(rgb{50, 54, 74}).Render(strings.Repeat("░", n-full))
}

// monHP merkt Position und Lebenspunkte aller Monster vor einer Aktion.
func (md *model) monHP() map[Pos]int {
	m := map[Pos]int{}
	for _, x := range md.g.Mon {
		m[x.Pos] = x.HP
	}
	return m
}

// noteHits vergleicht den Zustand vor und nach einer Aktion und setzt die Blitze.
// Nach einem Ebenenwechsel gibt es keinen Vergleich.
func (md *model) noteHits(floor, hp int, before map[Pos]int) {
	g := md.g
	md.fl = flash{cells: map[Pos]rune{}, hurt: g.P.HP < hp, ttl: flashTTL}
	if g.Floor == floor {
		now := md.monHP()
		for p, h := range before {
			switch n, ok := now[p]; {
			case ok && n < h:
				md.fl.cells[p] = '*'
			case !ok && !md.monsterNear(p):
				md.fl.cells[p] = 'x' // getötet
			}
		}
	}
	if len(md.fl.cells) == 0 && !md.fl.hurt {
		md.fl.ttl = 0
	}
}

// monsterNear: ein Monster, das sich nur bewegt hat, steht jetzt neben seinem alten Feld (kein Tod-Blitz).
func (md *model) monsterNear(p Pos) bool {
	for _, m := range md.g.Mon {
		if abs(m.Pos.X-p.X) <= 1 && abs(m.Pos.Y-p.Y) <= 1 {
			return true
		}
	}
	return false
}

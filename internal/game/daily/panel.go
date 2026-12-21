package daily

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
)

// Seitenpanel im ncurses-Stil: erscheint ab panelMinCols Spalten rechts neben der Karte.
const (
	panelMinCols = 104
	panelWidth   = 26 // inklusive Rahmen
)

func box(w int, lines []string, c rgb) string {
	st := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(c.color()).Width(w + 2)
	return st.Render(strings.Join(lines, "\n"))
}

func center(s string, w int) string {
	n := lipgloss.Width(s)
	if n >= w {
		return s
	}
	return strings.Repeat(" ", (w-n)/2) + s
}

// nearestMonster liefert das sichtbare Monster mit dem kleinsten Abstand (nil = keins).
func (md *model) nearestMonster() *Monster {
	g := md.g
	var best *Monster
	bd := 1 << 30
	for i := range g.Mon {
		m := &g.Mon[i]
		if !g.Vis[m.Pos.Y][m.Pos.X] {
			continue
		}
		d := max(abs(m.Pos.X-g.P.Pos.X), abs(m.Pos.Y-g.P.Pos.Y))
		if d < bd {
			best, bd = m, d
		}
	}
	return best
}

// sidePanel baut die drei Kästen (Held, Stand, Gegner), zusammen 22 Zeilen hoch.
func (md *model) sidePanel() string {
	g := md.g
	in := panelWidth - 2
	frame := rgb{150, 110, 70}

	hero := append(portrait(heroSprite, false),
		"LP "+hpBar(g.P.HP, g.P.MaxHP)+fmt.Sprintf(" %d", g.P.HP),
		fmt.Sprintf("Angriff +%d  Rüstung +%d", g.P.Sword, g.P.Armor))

	stand := []string{
		fmt.Sprintf("Ebene %d/%d   Tränke %d", g.Floor, Floors, g.P.Potions),
		"Gold " + fg(itemColor(ItemGold)).Render(fmt.Sprint(g.Gold)) + fmt.Sprintf("   Punkte %d", g.Score()),
	}

	foe := []string{fg(rgb{110, 116, 150}).Render(center("Kein Gegner in Sicht", in))}
	foeC := rgb{90, 96, 130}
	if m := md.nearestMonster(); m != nil {
		k := kinds[m.Kind]
		foeC = rgb{225, 70, 70}
		if m.Kind == bossKind {
			foeC = rgb{255, 90, 200}
		}
		_, hit := md.fl.cells[m.Pos]
		foe = append([]string{fg(foeC).Bold(true).Render(center(k.Name, in))}, portrait(m.Kind, hit && md.fl.ttl > 0)...)
		foe = append(foe, "LP "+hpBar(m.HP, k.HP)+fmt.Sprintf(" %d", m.HP))
	}
	for len(foe) < 8 { // feste Höhe, damit das Layout nicht springt
		foe = append(foe, "")
	}

	parts := []string{box(in, hero, frame), box(in, stand, frame), box(in, foe, foeC)}
	if md.miniInPanel() {
		parts = append(parts, box(in, md.panelMap(in), frame))
	}
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

// miniInPanel: Die Karte steht in der Sidebar, wenn das Fenster breit und hoch genug ist.
func (md *model) miniInPanel() bool { return md.w >= panelMinCols && md.h >= panelMapRows+24 }

// panelMapRows: Terminalzeilen der Sidebar-Karte samt Rahmen (8 Zeilen Karte + 2).
const panelMapRows = 10

// panelMap zeigt die ganze Kartenhöhe (H Zeilen) in H/2 Terminalzeilen, in der Breite um den Spieler.
func (md *model) panelMap(w int) []string {
	px := make([][]rgb, H)
	x0 := min(max(md.g.P.Pos.X-w/2, 0), W-w)
	for y := range H {
		px[y] = make([]rgb, w)
		for x := range w {
			px[y][x] = md.miniColor(Pos{x0 + x, y}, Pos{x0 + x - md.g.P.Pos.X, y - md.g.P.Pos.Y})
		}
	}
	return emitRows(px)
}

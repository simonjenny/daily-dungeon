// Package daily ist das erste Spielmodul: "Daily Dungeon".
//
// engine.go enthält nur reine Spiellogik (kein Terminal, kein SSH, keine DB):
// deterministische Dungeon-Erzeugung aus Datum + geheimem Salt und die
// rundenbasierte Spielmechanik. Gleiche Eingaben ergeben immer das gleiche Spiel.
package daily

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	"b65/dungeon/internal/sanitize"
)

const (
	W, H        = 76, 16 // Kartengrösse; passt mit UI in 80x24
	Floors      = 5
	StartHP     = 24
	PotionHeal  = 12
	viewRadius  = 7
	aggroRadius = 8
	maxMsgs     = 6
)

// Pos ist eine Kartenkoordinate.
type Pos struct{ X, Y int }

func (p Pos) add(dx, dy int) Pos { return Pos{p.X + dx, p.Y + dy} }

func abs(a int) int {
	if a < 0 {
		return -a
	}
	return a
}

func sign(a int) int {
	switch {
	case a < 0:
		return -1
	case a > 0:
		return 1
	}
	return 0
}

// Kind beschreibt einen Monstertyp.
type Kind struct {
	Name     string
	Glyph    byte
	HP       int
	Min, Max int // Schaden
	Score    int
	Tier     int // Ebenen-Stufe, ab der die Art auftaucht (Wächter: nie zufällig)
}

var kinds = [...]Kind{
	{"Ratte", 'r', 5, 1, 2, 5, 0},
	{"Fledermaus", 'b', 4, 1, 3, 8, 0},
	{"Kobold", 'k', 8, 2, 3, 10, 1},
	{"Skelett", 's', 12, 2, 4, 15, 2},
	{"Ork", 'o', 16, 3, 5, 20, 3},
	{"Wächter", 'W', 30, 3, 5, 100, 99},
	// ponytail: neue Arten unterscheiden sich nur durch Werte und Aussehen, kein Sonderverhalten
	{"Spinne", 'a', 7, 2, 3, 12, 1},
	{"Schleim", 'j', 9, 1, 3, 9, 0},
	{"Geist", 'g', 11, 2, 4, 18, 2},
	{"Zombie", 'z', 18, 2, 4, 20, 3},
	{"Dunkelmagier", 'm', 14, 3, 5, 25, 3},
	{"Troll", 'T', 26, 4, 6, 35, 4},
}

// pickKind wählt zufällig eine Art der Stufe tier oder der darunter.
func pickKind(rng *rand.Rand, tier int) int {
	var pool []int
	for i, k := range kinds {
		if k.Tier == tier || k.Tier == tier-1 {
			pool = append(pool, i)
		}
	}
	return pool[rng.IntN(len(pool))]
}

const (
	bossKind    = 5
	maxTierKind = 4
)

// Monster ist ein lebendes Monster auf der aktuellen Ebene.
type Monster struct {
	Kind int
	Pos  Pos
	HP   int
}

// Item-Glyphen sind zugleich die Typen.
const (
	ItemPotion = '!'
	ItemGold   = '$'
	ItemSword  = '/'
	ItemArmor  = '['
)

// Item liegt auf dem Boden.
type Item struct {
	Kind  byte
	Pos   Pos
	Value int
}

// Seed ist das geheime Tages-Seed: HMAC(salt, datum). Ohne Salt lässt sich
// der Dungeon nicht vorausberechnen.
type Seed [32]byte

func NewSeed(salt []byte, day string) Seed {
	m := hmac.New(sha256.New, salt)
	m.Write([]byte("daily-dungeon/v1/" + day))
	var s Seed
	copy(s[:], m.Sum(nil))
	return s
}

func (s Seed) rng(label string, n int) *rand.Rand {
	b := slices.Clone(s[:])
	b = append(b, label...)
	b = binary.BigEndian.AppendUint32(b, uint32(n))
	h := sha256.Sum256(b)
	return rand.New(rand.NewPCG(binary.LittleEndian.Uint64(h[0:8]), binary.LittleEndian.Uint64(h[8:16])))
}

// Level ist eine erzeugte Ebene (Ausgangszustand).
type Level struct {
	Tiles         [H][W]byte // '#' Wand, '.' Boden, '>' Treppe
	Start, Stairs Pos
	HasStairs     bool
	Monsters      []Monster
	Items         []Item
}

func (l *Level) walkable(p Pos) bool {
	return p.X >= 0 && p.Y >= 0 && p.X < W && p.Y < H && l.Tiles[p.Y][p.X] != '#'
}

type room struct{ x, y, w, h int }

func (r room) center() Pos { return Pos{r.x + r.w/2, r.y + r.h/2} }

// overlaps hält 1 Feld Abstand, damit Räume nicht verschmelzen.
func (r room) overlaps(o room) bool {
	return r.x-1 < o.x+o.w && o.x-1 < r.x+r.w && r.y-1 < o.y+o.h && o.y-1 < r.y+r.h
}

// Generate erzeugt Ebene floor (1..Floors) deterministisch aus dem Seed.
func Generate(seed Seed, floor int) *Level {
	rng := seed.rng("level", floor)
	l := &Level{}
	for y := range l.Tiles {
		for x := range l.Tiles[y] {
			l.Tiles[y][x] = '#'
		}
	}

	place := func(xlo, xhi int) room {
		w, h := 5+rng.IntN(7), 3+rng.IntN(4)
		return room{xlo + rng.IntN(xhi-xlo-w+1), 1 + rng.IntN(H-1-h), w, h}
	}
	// Zwei Räume in getrennten Dritteln garantieren Start links, Ziel rechts.
	rooms := []room{place(1, W/3), place(2*W/3, W-1)}
	for i := 0; i < 60 && len(rooms) < 9; i++ {
		r := place(1, W-1)
		if !slices.ContainsFunc(rooms, r.overlaps) {
			rooms = append(rooms, r)
		}
	}
	slices.SortFunc(rooms, func(a, b room) int {
		if c := a.center().X - b.center().X; c != 0 {
			return c
		}
		return a.center().Y - b.center().Y
	})

	for _, r := range rooms {
		for y := r.y; y < r.y+r.h; y++ {
			for x := r.x; x < r.x+r.w; x++ {
				l.Tiles[y][x] = '.'
			}
		}
	}
	// Korridore verbinden jeden Raum mit dem nächsten: Zusammenhang garantiert.
	for i := 1; i < len(rooms); i++ {
		a, b := rooms[i-1].center(), rooms[i].center()
		if rng.IntN(2) == 0 {
			l.hline(a.X, b.X, a.Y)
			l.vline(a.Y, b.Y, b.X)
		} else {
			l.vline(a.Y, b.Y, a.X)
			l.hline(a.X, b.X, b.Y)
		}
	}

	first, last := rooms[0], rooms[len(rooms)-1]
	l.Start = first.center()
	if floor < Floors {
		l.Stairs, l.HasStairs = last.center(), true
		l.Tiles[l.Stairs.Y][l.Stairs.X] = '>'
	}

	taken := map[Pos]bool{l.Start: true}
	if l.HasStairs {
		taken[l.Stairs] = true
	}
	free := func(r room) (Pos, bool) {
		for range 20 {
			p := Pos{r.x + rng.IntN(r.w), r.y + rng.IntN(r.h)}
			if !taken[p] {
				taken[p] = true
				return p, true
			}
		}
		return Pos{}, false
	}
	if floor == Floors { // Boss-Ebene: Wächter im letzten Raum
		taken[last.center()] = true
		l.Monsters = append(l.Monsters, Monster{bossKind, last.center(), kinds[bossKind].HP})
	}
	for i, r := range rooms {
		if i > 0 {
			for range rng.IntN(3) + floor/3 {
				tier := min(floor-1+rng.IntN(2), maxTierKind)
				kind := pickKind(rng, tier)
				if p, ok := free(r); ok {
					l.Monsters = append(l.Monsters, Monster{kind, p, kinds[kind].HP})
				}
			}
		}
		roll := rng.IntN(100)
		if roll >= 76 {
			continue
		}
		if p, ok := free(r); ok {
			it := Item{Pos: p}
			switch {
			case roll < 30:
				it.Kind, it.Value = ItemPotion, 1
			case roll < 60:
				it.Kind, it.Value = ItemGold, 5+rng.IntN(11)+floor*2
			case roll < 68:
				it.Kind, it.Value = ItemSword, 1
			default:
				it.Kind, it.Value = ItemArmor, 1
			}
			l.Items = append(l.Items, it)
		}
	}
	return l
}

func (l *Level) hline(x1, x2, y int) {
	for x := min(x1, x2); x <= max(x1, x2); x++ {
		l.Tiles[y][x] = '.'
	}
}

func (l *Level) vline(y1, y2, x int) {
	for y := min(y1, y2); y <= max(y1, y2); y++ {
		l.Tiles[y][x] = '.'
	}
}

// Player ist der Spielerzustand.
type Player struct {
	Pos                   Pos
	HP, MaxHP             int
	Sword, Armor, Potions int
}

// Grave ist ein Grabstein eines anderen Spielers auf der aktuellen Ebene.
type Grave struct {
	Pos           Pos
	Name, Message string
}

// Action ist eine Spieleraktion.
type Action int

const (
	Wait Action = iota
	Up
	Down
	Left
	Right
	Quaff
	Strike // Schlag in Blickrichtung (Gegner oder Fass/Kiste)
)

// Game ist ein laufender Versuch.
type Game struct {
	Seed  Seed
	Day   string
	Floor int
	Lvl   *Level
	Mon   []Monster
	Items []Item
	P     Player
	Seen  [H][W]bool
	Vis   [H][W]bool
	Turn  int
	Face  int         // Blickrichtung 0 N, 1 O, 2 S, 3 W (setzt die Oberfläche vor Strike)
	Props map[Pos]int // zerstörbare Fässer/Kisten/... der Ebene (Art = pr*)
	Msgs  []string

	Over, Won  bool
	Cause      string
	DeathPos   Pos
	DeathFloor int

	Gold, Kills, killScore int

	// LoadGraves liefert die Grabsteine für eine Ebene (optional).
	LoadGraves func(floor int) []Grave
	Graves     []Grave

	rng *rand.Rand
}

func New(seed Seed, day string, loadGraves func(int) []Grave) *Game {
	g := &Game{Seed: seed, Day: day, LoadGraves: loadGraves, rng: seed.rng("combat", 0)}
	g.P = Player{HP: StartHP, MaxHP: StartHP, Potions: 1}
	g.enter(1)
	g.say("Willkommen im Dungeon vom %s.", day)
	return g
}

func (g *Game) enter(floor int) {
	g.Floor = floor
	g.Lvl = Generate(g.Seed, floor)
	g.Mon = slices.Clone(g.Lvl.Monsters)
	g.Items = slices.Clone(g.Lvl.Items)
	g.P.Pos = g.Lvl.Start
	g.Seen, g.Vis = [H][W]bool{}, [H][W]bool{}
	g.Graves = nil
	if g.LoadGraves != nil {
		for _, gr := range g.LoadGraves(floor) {
			// Nur gültige Bodenfelder (Schutz vor veralteten/kaputten Daten).
			if g.Lvl.walkable(gr.Pos) && g.Lvl.Tiles[gr.Pos.Y][gr.Pos.X] == '.' {
				gr.Name, gr.Message = sanitize.Text(gr.Name, sanitize.NameMax), sanitize.Message(gr.Message)
				g.Graves = append(g.Graves, gr)
			}
		}
	}
	g.placeProps()
	g.reveal()
}

// placeProps stellt Fässer, Kisten usw. auf freie Bodenfelder (deterministisch aus Tag/Ebene, ohne Spiel-RNG).
func (g *Game) placeProps() {
	g.Props = map[Pos]int{}
	for y := range H {
		for x := range W {
			p := Pos{x, y}
			k, ok := g.propAt(x, y)
			open := 0 // freie Nachbarn: nie in Gängen und Türen (2 oder weniger), die Räume bleiben begehbar
			for _, d := range [...]Pos{{0, 1}, {0, -1}, {1, 0}, {-1, 0}} {
				if g.Lvl.walkable(p.add(d.X, d.Y)) {
					open++
				}
			}
			if !ok || open < 3 || p == g.Lvl.Start || p == g.Lvl.Stairs || g.monsterAt(p) >= 0 ||
				slices.ContainsFunc(g.Items, func(it Item) bool { return it.Pos == p }) ||
				slices.ContainsFunc(g.Graves, func(gr Grave) bool { return gr.Pos == p }) {
				continue
			}
			g.Props[p] = k
		}
	}
}

func (g *Game) say(format string, a ...any) {
	g.Msgs = append(g.Msgs, fmt.Sprintf(format, a...))
	if len(g.Msgs) > maxMsgs {
		g.Msgs = g.Msgs[len(g.Msgs)-maxMsgs:]
	}
}

func (g *Game) monsterAt(p Pos) int {
	return slices.IndexFunc(g.Mon, func(m Monster) bool { return m.Pos == p })
}

// Do führt eine Aktion aus. Rückgabe: wurde ein Zug verbraucht?
func (g *Game) Do(a Action) bool {
	if g.Over {
		return false
	}
	switch a {
	case Quaff:
		if g.P.Potions == 0 {
			g.say("Du hast keinen Heiltrank.")
			return false
		}
		g.P.Potions--
		healed := min(PotionHeal, g.P.MaxHP-g.P.HP)
		g.P.HP += healed
		g.say("Du trinkst einen Heiltrank (+%d LP).", healed)
	case Wait:
		// nur Zeit vergeht
	case Strike:
		to := g.P.Pos.add(faceDX[g.Face&3], faceDY[g.Face&3])
		if i := g.monsterAt(to); i >= 0 {
			g.attack(i)
		} else if k, ok := g.Props[to]; ok {
			g.smash(to, k)
		} else {
			g.say("Du schlägst ins Leere.")
		}
	case Up, Down, Left, Right:
		d := [...]Pos{Up: {0, -1}, Down: {0, 1}, Left: {-1, 0}, Right: {1, 0}}[a]
		to := g.P.Pos.add(d.X, d.Y)
		if !g.Lvl.walkable(to) {
			return false
		}
		if i := g.monsterAt(to); i >= 0 {
			g.say("%s steht im Weg. Leertaste: zuschlagen.", kinds[g.Mon[i].Kind].Name)
			return false
		}
		if k, ok := g.Props[to]; ok {
			g.say("%s versperrt den Weg. Leertaste: zerschlagen.", propNames[k])
			return false
		}
		{
			g.P.Pos = to
			g.pickup()
			g.graveNote()
			if g.Lvl.HasStairs && to == g.Lvl.Stairs {
				g.say("Du steigst hinab in Ebene %d.", g.Floor+1)
				g.enter(g.Floor + 1)
				g.Turn++
				return true // Monster der neuen Ebene bekommen keinen Gratiszug
			}
		}
	default:
		return false
	}
	if !g.Over {
		g.monstersAct()
	}
	g.Turn++
	g.reveal()
	return true
}

func (g *Game) attack(i int) {
	m := g.Mon[i]
	k := kinds[m.Kind]
	dmg := 2 + g.rng.IntN(3) + g.P.Sword
	m.HP -= dmg
	if m.HP > 0 {
		g.Mon[i].HP = m.HP
		g.say("Du triffst %s (-%d).", k.Name, dmg)
		return
	}
	g.say("Du erlegst %s!", k.Name)
	g.Kills++
	g.killScore += k.Score
	g.Mon = slices.Delete(g.Mon, i, i+1)
	if m.Kind == bossKind {
		g.Over, g.Won, g.Cause = true, true, "Sieg"
		g.say("Der Wächter fällt. Du hast den Dungeon bezwungen!")
	}
}

// smash zerstört ein Prop; Fässer und Kisten geben manchmal Beute.
func (g *Game) smash(p Pos, k int) {
	delete(g.Props, p)
	h := g.hash(p.X, p.Y, 7)
	switch {
	case k <= prCrate && h%11 == 0:
		g.Items = append(g.Items, Item{Kind: ItemPotion, Pos: p, Value: 1})
		g.say("%s zerbricht. Ein Heiltrank liegt darin!", propNames[k])
	case k <= prCrate && h%3 == 0:
		g.Items = append(g.Items, Item{Kind: ItemGold, Pos: p, Value: 2 + int(h>>8%9)})
		g.say("%s zerbricht. Gold klimpert heraus.", propNames[k])
	default:
		g.say("%s zerbricht.", propNames[k])
	}
}

func (g *Game) pickup() {
	i := slices.IndexFunc(g.Items, func(it Item) bool { return it.Pos == g.P.Pos })
	if i < 0 {
		return
	}
	it := g.Items[i]
	g.Items = slices.Delete(g.Items, i, i+1)
	switch it.Kind {
	case ItemPotion:
		g.P.Potions++
		g.say("Du findest einen Heiltrank.")
	case ItemGold:
		g.Gold += it.Value
		g.say("Du findest %d Gold.", it.Value)
	case ItemSword:
		g.P.Sword++
		g.say("Ein besseres Schwert! (Angriff +%d)", g.P.Sword)
	case ItemArmor:
		g.P.Armor++
		g.say("Eine Rüstung! (Schutz +%d)", g.P.Armor)
	}
}

func (g *Game) graveNote() {
	for _, gr := range g.Graves {
		if gr.Pos == g.P.Pos {
			if gr.Message == "" {
				g.say("Hier ruht %s.", gr.Name)
			} else {
				g.say("Hier ruht %s: \"%s\"", gr.Name, gr.Message)
			}
		}
	}
}

func (g *Game) monstersAct() {
	for i := range g.Mon {
		m := &g.Mon[i]
		k := kinds[m.Kind]
		dx, dy := g.P.Pos.X-m.Pos.X, g.P.Pos.Y-m.Pos.Y
		switch dist := abs(dx) + abs(dy); {
		case dist == 1:
			dmg := max(1, k.Min+g.rng.IntN(k.Max-k.Min+1)-g.P.Armor)
			g.P.HP -= dmg
			g.say("%s trifft dich (-%d).", k.Name, dmg)
			if g.P.HP <= 0 {
				g.P.HP = 0
				g.Over, g.Cause = true, k.Name
				g.DeathPos, g.DeathFloor = g.P.Pos, g.Floor
				g.say("Du stirbst. (%s)", k.Name)
				return
			}
		case max(abs(dx), abs(dy)) <= aggroRadius:
			// ponytail: gierige Schritte statt Pfadsuche; Monster können an Wänden hängen.
			steps := [2]Pos{{sign(dx), 0}, {0, sign(dy)}}
			if abs(dy) > abs(dx) {
				steps[0], steps[1] = steps[1], steps[0]
			}
			for _, s := range steps {
				to := m.Pos.add(s.X, s.Y)
				if _, prop := g.Props[to]; s != (Pos{}) && !prop && g.Lvl.walkable(to) && to != g.P.Pos && g.monsterAt(to) < 0 {
					m.Pos = to
					break
				}
			}
		}
	}
}

// reveal berechnet die Sicht (Radius + Sichtlinie) und merkt Erforschtes.
func (g *Game) reveal() {
	g.Vis = [H][W]bool{}
	p := g.P.Pos
	for y := max(0, p.Y-viewRadius); y <= min(H-1, p.Y+viewRadius); y++ {
		for x := max(0, p.X-viewRadius); x <= min(W-1, p.X+viewRadius); x++ {
			if g.los(p, Pos{x, y}) {
				g.Vis[y][x], g.Seen[y][x] = true, true
			}
		}
	}
}

// los: Bresenham von a nach b; Wände dazwischen blockieren, das Ziel selbst
// (auch eine Wand) ist noch sichtbar.
func (g *Game) los(a, b Pos) bool {
	dx, dy := abs(b.X-a.X), -abs(b.Y-a.Y)
	sx, sy := 1, 1
	if b.X < a.X {
		sx = -1
	}
	if b.Y < a.Y {
		sy = -1
	}
	err := dx + dy
	for a != b {
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			a.X += sx
		}
		if e2 <= dx {
			err += dx
			a.Y += sy
		}
		if a != b && g.Lvl.Tiles[a.Y][a.X] == '#' {
			return false
		}
	}
	return true
}

// Score: Gold + Abschüsse + Tiefe (+ Siegbonus).
func (g *Game) Score() int {
	s := g.Gold + g.killScore + (g.Floor-1)*25
	if g.Won {
		s += 200 + g.P.HP*5
	}
	return s
}

// Cleared: Anzahl abgeschlossener Ebenen.
func (g *Game) Cleared() int {
	if g.Won {
		return Floors
	}
	return g.Floor - 1
}

// ShareText ist das teilbare Ergebnis (Emoji-Raster, ohne Spoiler).
func (g *Game) ShareText() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Daily Dungeon %s\n", g.Day)
	for i := 1; i <= Floors; i++ {
		switch {
		case i <= g.Cleared():
			b.WriteString("🟩")
		case i == g.Floor && !g.Won:
			b.WriteString("💀")
		default:
			b.WriteString("⬛")
		}
	}
	if g.Won {
		b.WriteString(" 🏆")
	}
	fmt.Fprintf(&b, "\nPunkte: %d", g.Score())
	return b.String()
}

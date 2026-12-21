package daily

import (
	"math/rand/v2"
	"strings"
	"testing"
)

var testSalt = []byte("test-salt-0123456789")

func reachable(l *Level, from Pos) map[Pos]bool {
	seen := map[Pos]bool{from: true}
	q := []Pos{from}
	for len(q) > 0 {
		p := q[0]
		q = q[1:]
		for _, d := range []Pos{{0, 1}, {0, -1}, {1, 0}, {-1, 0}} {
			n := p.add(d.X, d.Y)
			if l.walkable(n) && !seen[n] {
				seen[n] = true
				q = append(q, n)
			}
		}
	}
	return seen
}

func TestGenerateDeterministic(t *testing.T) {
	s := NewSeed(testSalt, "2026-12-21")
	for f := 1; f <= Floors; f++ {
		a, b := Generate(s, f), Generate(s, f)
		if a.Tiles != b.Tiles || a.Start != b.Start || len(a.Monsters) != len(b.Monsters) || len(a.Items) != len(b.Items) {
			t.Fatalf("Ebene %d nicht deterministisch", f)
		}
	}
}

func TestSaltAndDayChangeDungeon(t *testing.T) {
	a := Generate(NewSeed(testSalt, "2026-12-21"), 1)
	if b := Generate(NewSeed([]byte("other-salt-0123456789"), "2026-12-21"), 1); a.Tiles == b.Tiles {
		t.Fatal("anderer Salt ergibt gleichen Dungeon")
	}
	if b := Generate(NewSeed(testSalt, "2026-12-22"), 1); a.Tiles == b.Tiles {
		t.Fatal("anderer Tag ergibt gleichen Dungeon")
	}
}

func TestLevelsConnected(t *testing.T) {
	for i := range 200 {
		s := NewSeed(testSalt, "day-"+string(rune('a'+i%26))+string(rune('A'+i/26)))
		for f := 1; f <= Floors; f++ {
			l := Generate(s, f)
			r := reachable(l, l.Start)
			if l.HasStairs != (f < Floors) || (l.HasStairs && !r[l.Stairs]) {
				t.Fatalf("Treppe nicht erreichbar (Seed %d, Ebene %d)", i, f)
			}
			if l.Start.X >= l.Stairs.X && l.HasStairs {
				t.Fatalf("Start nicht links vom Ziel")
			}
			for _, m := range l.Monsters {
				if !r[m.Pos] || m.Pos == l.Start {
					t.Fatalf("Monster unerreichbar oder auf Start")
				}
			}
			for _, it := range l.Items {
				if !r[it.Pos] {
					t.Fatalf("Item unerreichbar")
				}
			}
			if (f == Floors) != (len(l.Monsters) > 0 && l.Monsters[0].Kind == bossKind) {
				t.Fatalf("Boss nur auf der letzten Ebene")
			}
		}
	}
}

// bot spielt zufällig; prüft Invarianten und Terminierung.
func bot(seed int, g *Game) {
	r := rand.New(rand.NewPCG(uint64(seed), 1))
	for i := 0; i < 20000 && !g.Over; i++ {
		g.Do(Action(r.IntN(7)))
		if g.P.HP < 0 || g.P.HP > g.P.MaxHP || !g.Lvl.walkable(g.P.Pos) {
			panic("Invariante verletzt")
		}
		for _, m := range g.Mon {
			if !g.Lvl.walkable(m.Pos) || m.Pos == g.P.Pos {
				panic("Monster ungültig")
			}
		}
	}
}

func TestRandomBot(t *testing.T) {
	for i := range 30 {
		g := New(NewSeed(testSalt, "bot"), "bot", nil)
		bot(i, g)
	}
}

func TestGameDeterministic(t *testing.T) {
	run := func() *Game {
		g := New(NewSeed(testSalt, "d"), "d", nil)
		bot(7, g)
		return g
	}
	a, b := run(), run()
	if a.Score() != b.Score() || a.Turn != b.Turn || a.P != b.P || a.Cause != b.Cause {
		t.Fatal("gleiche Aktionen, anderes Ergebnis")
	}
}

func TestWalkIntoWallNoTurn(t *testing.T) {
	g := New(NewSeed(testSalt, "w"), "w", nil)
	for g.Lvl.walkable(g.P.Pos.add(-1, 0)) {
		g.P.Pos.X--
	}
	if g.Do(Left) {
		t.Fatal("Wand kostet keinen Zug")
	}
}

func TestPotion(t *testing.T) {
	g := New(NewSeed(testSalt, "p"), "p", nil)
	g.Mon = nil
	g.P.HP = 5
	g.Do(Quaff)
	if g.P.HP != 5+PotionHeal || g.P.Potions != 0 {
		t.Fatalf("%+v", g.P)
	}
	if g.Do(Quaff) {
		t.Fatal("ohne Trank kein Zug")
	}
	g.P.HP = g.P.MaxHP - 1
	g.P.Potions = 1
	g.Do(Quaff)
	if g.P.HP != g.P.MaxHP {
		t.Fatal("Heilung über Maximum")
	}
}

func TestGravesSanitizedAndFiltered(t *testing.T) {
	l := Generate(NewSeed(testSalt, "g"), 1)
	g := New(NewSeed(testSalt, "g"), "g", func(int) []Grave {
		return []Grave{{Pos: Pos{0, 0}, Name: "Wand"}, {Pos: l.Start, Name: "A\x1b[2Jb", Message: "\x07hi"}}
	})
	if len(g.Graves) != 1 || strings.ContainsAny(g.Graves[0].Name+g.Graves[0].Message, "\x1b\x07") {
		t.Fatalf("%+v", g.Graves)
	}
}

func TestShareText(t *testing.T) {
	g := New(NewSeed(testSalt, "s"), "2026-12-21", nil)
	g.Floor, g.Over = 3, true
	got := g.ShareText()
	if !strings.Contains(got, "🟩🟩💀⬛⬛") || !strings.Contains(got, "Punkte:") {
		t.Fatal(got)
	}
	g.Won = true
	if !strings.Contains(g.ShareText(), "🟩🟩🟩🟩🟩 🏆") {
		t.Fatal(g.ShareText())
	}
}

func TestStrikeNotBump(t *testing.T) {
	g := New(NewSeed(testSalt, "s"), "s", nil)
	g.Mon, g.Props = []Monster{{Kind: 0, Pos: g.P.Pos.add(1, 0)}}, map[Pos]int{}
	g.Lvl.Tiles[g.P.Pos.Y][g.P.Pos.X+1] = '.'
	hp := g.Mon[0].HP
	if g.Do(Right) || g.Mon[0].HP != hp {
		t.Fatal("Hineinlaufen darf nicht angreifen und kostet keinen Zug")
	}
	g.Face = 1
	if !g.Do(Strike) || (len(g.Mon) > 0 && g.Mon[0].HP >= hp) {
		t.Fatal("Strike muss treffen")
	}
}

func TestSmashProp(t *testing.T) {
	g := New(NewSeed(testSalt, "s"), "s", nil)
	p := g.P.Pos.add(1, 0)
	g.Mon, g.Props = nil, map[Pos]int{p: prBarrel}
	g.Lvl.Tiles[p.Y][p.X] = '.'
	if g.Do(Right) {
		t.Fatal("Prop blockiert den Weg")
	}
	g.Face = 1
	g.Do(Strike)
	if _, ok := g.Props[p]; ok {
		t.Fatal("Prop sollte zerstört sein")
	}
	if !g.Do(Right) || g.P.Pos != p {
		t.Fatal("Weg frei nach dem Zerschlagen")
	}
}

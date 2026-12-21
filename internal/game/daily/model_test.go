package daily

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"b65/dungeon/internal/game"
	"b65/dungeon/internal/store"
)

func key(s string) tea.Msg {
	if s == "space" {
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	if len(s) == 1 {
		return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
	}
	codes := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight}
	return tea.KeyPressMsg{Code: codes[s]}
}

const fpX = "SHA256:" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
const fpY = "SHA256:" + "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"

func testModule(t *testing.T) *Module {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }
	return &Module{St: st, Salt: testSalt, Loc: time.UTC, Now: now}
}

// playUntilDeath spielt zufällig, bis das Epitaph verlangt wird.
func playUntilDeath(t *testing.T, md *model) {
	t.Helper()
	r := rand.New(rand.NewPCG(3, 4))
	keys := []string{"up", "down", "left", "right", "e", ".", "space", "space"}
	for i := 0; i < 200000 && md.ph == phPlay; i++ {
		md.Update(key(keys[r.IntN(len(keys))]))
	}
	if md.ph != phEpitaph {
		t.Fatalf("kein Tod nach vielen Zügen (Phase %d, Won=%v)", md.ph, md.g.Won)
	}
}

func TestDeathTombstoneGhost(t *testing.T) {
	m := testModule(t)
	_, _ = m.St.CreatePlayer(fpX, "Xena")
	_, _ = m.St.CreatePlayer(fpY, "Yuri")

	a := m.New(game.Player{Fingerprint: fpX, Name: "Xena"}, 80, 24).(*model)
	a.Update(key("enter")) // Heute spielen
	if a.ph != phPlay {
		t.Fatalf("Phase %d, note %q", a.ph, a.note)
	}
	playUntilDeath(t, a)
	deathFloor, deathPos := a.g.DeathFloor, a.g.DeathPos
	for _, r := range "Rache!" {
		a.Update(key(string(r)))
	}
	a.Update(tea.PasteMsg{Content: "\x1b[2J\x07" + strings.Repeat("x", 500)})
	a.Update(key("enter"))
	if a.ph != phResult {
		t.Fatalf("Phase %d", a.ph)
	}
	ts, _ := m.St.Tombstones("2026-12-21", deathFloor, 10)
	if len(ts) != 1 || ts[0].X != deathPos.X || ts[0].Y != deathPos.Y || ts[0].Name != "Xena" {
		t.Fatalf("%+v", ts)
	}
	if n := len([]rune(ts[0].Message)); n > 60 || strings.ContainsAny(ts[0].Message, "\x1b\x07") || !strings.HasPrefix(ts[0].Message, "Rache!") {
		t.Fatalf("Message: %q", ts[0].Message)
	}
	if r, found, _ := m.St.Run(fpX, "2026-12-21"); !found || !r.Finished || r.Score != a.g.Score() {
		t.Fatalf("%+v", r)
	}
	if !strings.Contains(a.View().Content, "💀") {
		t.Fatal("Ergebnis ohne Emoji-Raster")
	}

	// Spieler Y sieht das Grab auf der Ebene.
	b := m.New(game.Player{Fingerprint: fpY, Name: "Yuri"}, 80, 24).(*model)
	b.Update(key("enter"))
	b.g.enter(deathFloor)
	found := false
	for _, gr := range b.g.Graves {
		found = found || (gr.Pos == deathPos && gr.Name == "Xena")
	}
	if !found {
		t.Fatalf("Grab nicht geladen: %+v", b.g.Graves)
	}
}

func TestEpitaphSkipAndFinalize(t *testing.T) {
	m := testModule(t)
	_, _ = m.St.CreatePlayer(fpX, "Xena")
	a := m.New(game.Player{Fingerprint: fpX, Name: "Xena"}, 80, 24).(*model)
	a.Update(key("enter"))
	playUntilDeath(t, a)
	a.Finalize() // Verbindung bricht im Epitaph ab: Run + Grabstein ohne Text
	a.Finalize() // idempotent
	ts, _ := m.St.Tombstones("2026-12-21", a.g.DeathFloor, 10)
	if len(ts) != 1 || ts[0].Message != "" {
		t.Fatalf("%+v", ts)
	}
	if r, _, _ := m.St.Run(fpX, "2026-12-21"); !r.Finished {
		t.Fatal("Run offen")
	}
}

func TestGiveUpHasNoTombstone(t *testing.T) {
	m := testModule(t)
	_, _ = m.St.CreatePlayer(fpX, "Xena")
	a := m.New(game.Player{Fingerprint: fpX, Name: "Xena"}, 80, 24).(*model)
	a.Update(key("enter"))
	a.Update(key("q"))
	a.Update(key("right")) // bricht Bestätigung ab
	if a.ph != phPlay {
		t.Fatal("zu früh beendet")
	}
	a.Update(key("q"))
	a.Update(key("q"))
	if a.ph != phResult {
		t.Fatalf("Phase %d", a.ph)
	}
	for f := 1; f <= Floors; f++ {
		if ts, _ := m.St.Tombstones("2026-12-21", f, 10); len(ts) != 0 {
			t.Fatal("Grabstein trotz Aufgeben")
		}
	}
}

func TestLeaderboardView(t *testing.T) {
	m := testModule(t)
	_, _ = m.St.CreatePlayer(fpX, "Xena")
	_ = m.St.StartRun(fpX, "2026-12-21")
	_ = m.St.FinishRun(fpX, "2026-12-21", 77, 3, "x")
	a := m.New(game.Player{Fingerprint: fpY, Name: "Yuri"}, 80, 24).(*model)
	a.Update(key("down"))
	a.Update(key("enter"))
	v := a.View().Content
	if a.ph != phBoard || !strings.Contains(v, "Xena") || !strings.Contains(v, "77") {
		t.Fatalf("%q", v)
	}
	// Karte passt in 80x24
	a.Update(key("esc"))
	a.Update(key("up"))
	a.Update(key("enter"))
	for i, l := range strings.Split(a.View().Content, "\n") {
		if w := lipglossWidth(l); w > 80 {
			t.Fatalf("Zeile %d zu breit (%d)", i, w)
		}
	}
}

func lipglossWidth(s string) int { return lipgloss.Width(s) }

func TestReplayOnlyWhenEnabled(t *testing.T) {
	for _, replay := range []bool{false, true} {
		m := testModule(t)
		m.Replay = replay
		_, _ = m.St.CreatePlayer(fpX, "Xena")
		for i := 0; i < 2; i++ {
			a := m.New(game.Player{Fingerprint: fpX, Name: "Xena"}, 80, 24).(*model)
			a.Update(key("enter")) // Daily Dungeon starten
			if i == 0 {
				a.Update(key("q"))
				a.Update(key("q"))
				a.Update(key("enter")) // zurück ins Menü
				continue
			}
			if got := a.ph == phPlay; got != replay {
				t.Fatalf("replay=%v: zweiter Versuch gestartet=%v", replay, got)
			}
		}
	}
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func startedModel(t *testing.T, w int) *model {
	t.Helper()
	m := testModule(t)
	a := m.New(game.Player{Name: "Gast"}, w, 24).(*model) // Gast: keine DB nötig
	a.Update(key("enter"))
	if a.ph != phPlay {
		t.Fatal("Spiel nicht gestartet")
	}
	return a
}

func TestView3DAllFacingsAndRandomPlay(t *testing.T) {
	a := startedModel(t, 80)
	r := rand.New(rand.NewPCG(9, 9))
	keys := []string{"up", "down", "left", "right", "e", ".", "space"}
	for i := 0; i < 3000 && a.ph == phPlay; i++ {
		a.view3 = i%2 == 0
		a.face = r.IntN(4)
		var out string
		if a.view3 {
			out = a.view3D()
			lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
			pw, rows := a.viewDims()
			if len(lines) != rows {
				t.Fatalf("3D: %d Zeilen statt %d", len(lines), rows)
			}
			for _, l := range lines {
				if n := lipgloss.Width(ansiRe.ReplaceAllString(l, "")); n != pw {
					t.Fatalf("3D-Zeile %d Spalten statt %d", n, pw)
				}
			}
		}
		a.Update(key(keys[r.IntN(len(keys))]))
	}
}

func TestTurningCostsNoTurn(t *testing.T) {
	a := startedModel(t, 80)
	if !a.view3 {
		t.Fatal("3D nicht der Startmodus")
	}
	hp, pos, f := a.g.P.HP, a.g.P.Pos, a.face
	a.Update(key("right"))
	if a.face != (f+1)%4 || a.g.P.Pos != pos || a.g.P.HP != hp {
		t.Fatalf("Drehen: face %d->%d pos %v->%v", f, a.face, pos, a.g.P.Pos)
	}
}

func TestWidePanelFits(t *testing.T) {
	for _, w := range []int{80, panelMinCols, 140} {
		a := startedModel(t, w)
		a.Update(tea.WindowSizeMsg{Width: w, Height: 30})
		for _, v3 := range []bool{false, true} {
			a.view3 = v3
			out := ansiRe.ReplaceAllString(a.playView(), "")
			for _, l := range strings.Split(out, "\n") {
				if n := lipgloss.Width(l); n > w {
					t.Fatalf("w=%d v3=%v: Zeile mit %d Spalten", w, v3, n)
				}
			}
			if has := strings.Contains(out, "╭──"); has != (w >= panelMinCols) {
				t.Fatalf("w=%d: Panel sichtbar=%v", w, has)
			}
			if n := strings.Count(out, "\n") + 1; n > 30 {
				t.Fatalf("w=%d: %d Zeilen (max 30)", w, n)
			}
		}
	}
}

func TestAnimationRestsWhenIdle(t *testing.T) {
	a := startedModel(t, 80)
	g := a.gen
	for i := 0; i < idleTicks+5; i++ {
		_, cmd := a.Update(tickMsg{g})
		if i > idleTicks && cmd != nil {
			t.Fatal("Tick-Kette läuft trotz Untätigkeit weiter")
		}
	}
	if !a.stopped {
		t.Fatal("nicht angehalten")
	}
	_, cmd := a.Update(key("up"))
	if cmd == nil || a.stopped || a.gen == g {
		t.Fatal("Taste weckt die Animation nicht auf")
	}
}

func TestMinimapMovesToSidebarWhenTall(t *testing.T) {
	a := startedModel(t, 120)
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if !a.miniInPanel() {
		t.Fatal("Karte nicht in der Sidebar")
	}
	out := ansiRe.ReplaceAllString(a.playView(), "")
	if n := strings.Count(out, "╭──"); n != 4 {
		t.Fatalf("%d Kästen statt 4", n)
	}
	for _, l := range strings.Split(out, "\n") {
		if lipgloss.Width(l) > 120 {
			t.Fatal("Zeile zu breit")
		}
	}
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	if a.miniInPanel() {
		t.Fatal("zu niedrig, Karte müsste im Bild bleiben")
	}
}

func TestBigWindowIsFilled(t *testing.T) {
	a := startedModel(t, 200)
	a.Update(tea.WindowSizeMsg{Width: 200, Height: 46})
	cols, rows := a.viewDims()
	if cols < 150 || rows < 38 {
		t.Fatalf("Ansicht nutzt das Fenster nicht: %dx%d", cols, rows)
	}
	out := ansiRe.ReplaceAllString(a.playView(), "")
	if n := strings.Count(out, "\n") + 1; n > 46 {
		t.Fatalf("%d Zeilen > 46", n)
	}
	for _, l := range strings.Split(out, "\n") {
		if lipgloss.Width(l) > 200 {
			t.Fatal("Zeile zu breit")
		}
	}
}

// Alle Menübilder müssen in 80x24 passen (Breite und Höhe).
func TestMenusFitSmallTerminal(t *testing.T) {
	m := testModule(t)
	a := m.New(game.Player{Name: "Gast"}, 80, 24).(*model)
	a.g = New(NewSeed([]byte("x"), "2026-12-21"), "2026-12-21", nil)
	a.g.Cause = "Ork"
	a.in.Paste("Hallo Welt, ich war hier")
	for name, v := range map[string]string{"menu": a.menuView(), "epitaph": a.epitaphView(), "result": a.resultView(), "board": a.boardView()} {
		lines := strings.Split(ansiRe.ReplaceAllString(v, ""), "\n")
		if len(lines) > 24 {
			t.Errorf("%s: %d Zeilen", name, len(lines))
		}
		for _, l := range lines {
			if w := lipgloss.Width(l); w > 80 {
				t.Errorf("%s: Zeile %d breit: %q", name, w, l)
			}
		}
	}
}

func TestWeaponSwingRenders(t *testing.T) {
	a := startedModel(t, 120)
	a.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	for sword := range 7 {
		a.g.P.Sword = sword
		_ = a.View()
		a.Update(key("space"))
		if a.swing != swingTicks {
			t.Fatal("Schlag startet die Animation nicht")
		}
		for a.swing > 0 {
			_ = a.View()
			a.swing--
		}
	}
}

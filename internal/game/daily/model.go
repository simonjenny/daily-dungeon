package daily

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"b65/dungeon/internal/game"
	"b65/dungeon/internal/sanitize"
	"b65/dungeon/internal/store"
)

const graveLimit = 10 // Grabsteine pro Ebene

// Module ist das Spielmodul "Daily Dungeon" für das Hauptmenü.
type Module struct {
	St   *store.Store
	Salt []byte
	Loc  *time.Location
	Now  func() time.Time // nil = time.Now
	// Replay erlaubt mehrere Versuche pro Tag (nur Entwicklung, ersetzt den Tageslauf desselben Schlüssels).
	Replay bool
}

func (m *Module) Title() string { return "Daily Dungeon" }

func (m *Module) day() string {
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	return now().In(m.Loc).Format("2006-01-02")
}

func (m *Module) New(p game.Player, w, h int) tea.Model {
	return &model{m: m, p: p, day: m.day(), w: w, h: h, face: 1, view3: true, in: game.Input{Max: sanitize.MessageMax}}
}

type phase int

const (
	phMenu phase = iota
	phPlay
	phEpitaph
	phResult
	phBoard
)

type model struct {
	m   *Module
	p   game.Player
	day string

	ph      phase
	sel     int
	note    string
	g       *Game
	started bool // Run in der DB eröffnet
	done    bool // Run abgeschlossen
	confirm bool // q einmal gedrückt
	in      game.Input
	w       int   // Terminalbreite (für das Seitenpanel)
	face    int   // Blickrichtung 0 N, 1 O, 2 S, 3 W (3D-Ansicht)
	h       int   // Fensterhöhe
	view3   bool  // Ego-Perspektive statt Draufsicht
	t, gen  int   // Animationstakt, Generation der Tick-Kette
	idle    int   // Takte seit der letzten Taste
	stopped bool  // Tick-Kette wegen Untätigkeit beendet
	fl      flash // kurze Treffer-Blitze
	swing   int   // verbleibende Takte der Schlag-Animation

	boardDay, boardAll []store.Entry
}

func (md *model) Init() tea.Cmd { return nil }

// Finalize beendet einen offenen Run, wenn die Verbindung abbricht (idempotent).
func (md *model) Finalize() {
	if md.g == nil || !md.started || md.done {
		return
	}
	if md.g.Over {
		md.conclude("") // gestorben, aber Epitaph nicht mehr abgegeben
		return
	}
	md.g.Cause = "Verbindung getrennt"
	md.finish()
}

func (md *model) finish() {
	if md.done || !md.started {
		return
	}
	md.done = true
	// ponytail: Fehler beim Speichern nur anzeigen, der Spieler soll nicht hängen bleiben.
	if err := md.m.St.FinishRun(md.p.Fingerprint, md.day, md.g.Score(), md.g.Floor, md.g.Cause); err != nil {
		md.note = "Ergebnis konnte nicht gespeichert werden."
	}
}

// conclude schliesst einen beendeten Run ab: Grabstein (nur bei Tod) + Ergebnis.
func (md *model) conclude(msg string) {
	g := md.g
	if md.started && !md.done && g.Over && !g.Won && g.Cause != "aufgegeben" {
		err := md.m.St.AddTombstone(store.Tombstone{
			FP: md.p.Fingerprint, Day: md.day, Floor: g.DeathFloor,
			X: g.DeathPos.X, Y: g.DeathPos.Y, Name: md.p.Name, Message: msg,
		})
		if err != nil {
			md.note = "Grabstein konnte nicht gespeichert werden."
		}
	}
	md.finish()
}

func (md *model) start() {
	md.note = ""
	if !md.p.Guest() {
		if md.m.Replay {
			if err := md.m.St.ResetDay(md.p.Fingerprint, md.day); err != nil {
				md.note = "Zurücksetzen fehlgeschlagen."
				return
			}
		}
		switch err := md.m.St.StartRun(md.p.Fingerprint, md.day); {
		case errors.Is(err, store.ErrAlreadyPlayed):
			md.note = "Heute schon gespielt. Morgen gibt es einen neuen Dungeon!"
			return
		case err != nil:
			md.note = "Spiel konnte nicht gestartet werden."
			return
		}
		md.started = true
	}
	loader := func(floor int) []Grave {
		ts, err := md.m.St.Tombstones(md.day, floor, graveLimit)
		if err != nil {
			return nil
		}
		gs := make([]Grave, 0, len(ts))
		for _, t := range ts {
			if t.FP != md.p.Fingerprint { // eigenen Stein sieht man nicht doppelt
				gs = append(gs, Grave{Pos{t.X, t.Y}, t.Name, t.Message})
			}
		}
		return gs
	}
	md.g = New(NewSeed(md.m.Salt, md.day), md.day, loader)
	md.done, md.confirm, md.ph = false, false, phPlay
	md.gen++
	md.idle, md.stopped = 0, false
	md.fl = flash{}
}

func (md *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if p, ok := msg.(tea.PasteMsg); ok && md.ph == phEpitaph {
		md.in.Paste(p.Content)
		return md, nil
	}
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		md.w, md.h = ws.Width, ws.Height
		return md, nil
	}
	if t, ok := msg.(tickMsg); ok {
		if md.ph != phPlay || t.gen != md.gen {
			return md, nil // Kette endet
		}
		md.idle++
		if md.idle > idleTicks { // keine Taste mehr: Animation (und Ausgabe) ruhen lassen
			md.stopped = true
			return md, nil
		}
		md.t++
		if md.fl.ttl > 0 {
			md.fl.ttl--
		}
		if md.swing > 0 {
			md.swing--
		}
		return md, tick(md.gen)
	}
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return md, nil
	}
	switch md.ph {
	case phMenu:
		return md.menuKey(k.String())
	case phPlay:
		md.playKey(k.String())
		md.idle = 0
		if md.stopped && md.ph == phPlay {
			md.stopped = false
			md.gen++
			return md, tick(md.gen)
		}
	case phEpitaph:
		switch {
		case k.String() == "esc":
			md.conclude("")
			md.ph = phResult
		case md.in.Key(k):
			md.conclude(sanitize.Message(md.in.String()))
			md.ph = phResult
		}
	case phResult, phBoard:
		if s := k.String(); s == "enter" || s == "esc" || s == "q" || s == "space" {
			md.ph, md.note = phMenu, ""
		}
	}
	return md, nil
}

func (md *model) menuKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "up", "k":
		md.sel = (md.sel + 2) % 3
	case "down", "j":
		md.sel = (md.sel + 1) % 3
	case "esc", "q":
		return md, func() tea.Msg { return game.Done{} }
	case "enter", "space":
		switch md.sel {
		case 0:
			md.start()
			if md.ph == phPlay {
				return md, tick(md.gen)
			}
		case 1:
			md.loadBoard()
		default:
			return md, func() tea.Msg { return game.Done{} }
		}
	}
	return md, nil
}

func (md *model) loadBoard() {
	var err1, err2 error
	md.boardDay, err1 = md.m.St.Daily(md.day, 10)
	md.boardAll, err2 = md.m.St.AllTime(10)
	md.note = ""
	if err1 != nil || err2 != nil {
		md.note = "Rangliste nicht verfügbar."
	}
	md.ph = phBoard
}

var moves = map[string]Action{
	"up": Up, "k": Up, "w": Up, "down": Down, "j": Down, "s": Down,
	"left": Left, "h": Left, "a": Left, "right": Right, "l": Right, "d": Right,
	"e": Quaff, ".": Wait, "space": Strike,
}

func (md *model) playKey(k string) {
	g := md.g
	if k == "q" {
		if !md.confirm {
			md.confirm = true
			return
		}
		g.Over, g.Cause = true, "aufgegeben"
		md.over()
		return
	}
	md.confirm = false
	if k == "v" {
		md.view3 = !md.view3
		return
	}
	a, ok := moves[k]
	if !ok {
		return
	}
	if md.view3 {
		// Ego-Perspektive: links/rechts drehen (kostet keinen Zug), hoch/runter gehen vor/zurück.
		switch a {
		case Left:
			md.face = (md.face + 3) % 4
			return
		case Right:
			md.face = (md.face + 1) % 4
			return
		case Up:
			a = faceAction[md.face]
		case Down:
			a = faceAction[(md.face+2)%4]
		}
	} else if f, ok := actionFace[a]; ok {
		md.face = f // die Draufsicht merkt sich die Blickrichtung für den Wechsel
	}
	floor, hp, before := g.Floor, g.P.HP, md.monHP()
	g.Face = md.face
	if a == Strike {
		md.swing = swingTicks
	}
	g.Do(a)
	md.noteHits(floor, hp, before)
	if g.Over {
		md.over()
	}
}

var faceAction = [4]Action{Up, Right, Down, Left}
var actionFace = map[Action]int{Up: 0, Right: 1, Down: 2, Left: 3}

// over leitet nach Spielende in Epitaph (nur Spieler mit Schlüssel nach Tod) oder Ergebnis.
func (md *model) over() {
	g := md.g
	if !md.p.Guest() && !g.Won && g.Cause != "aufgegeben" {
		md.in = game.Input{Max: sanitize.MessageMax}
		md.ph = phEpitaph
		return
	}
	md.conclude("")
	md.ph = phResult
}

var (
	dim    = lipgloss.NewStyle().Faint(true)
	bold   = lipgloss.NewStyle().Bold(true)
	red    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	yellow = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
)

func (md *model) View() tea.View {
	switch md.ph {
	case phPlay:
		return tea.NewView(md.playView())
	case phEpitaph:
		return tea.NewView(md.epitaphView())
	case phResult:
		return tea.NewView(md.resultView())
	case phBoard:
		return tea.NewView(md.boardView())
	}
	return tea.NewView(md.menuView())
}

func (md *model) menuView() string {
	items := [...]struct{ t, d string }{
		{"Heute spielen", "Dein Lauf durch fünf Ebenen"},
		{"Rangliste", "Die Besten von heute und aller Zeiten"},
		{"Zurück", "Verbindung beenden"},
	}
	const lw = 50
	var l strings.Builder
	l.WriteString(yellow.Render("DAILY DUNGEON") + dim.Render("  "+md.day) + "\n" + game.Rule(lw-4) + "\n")
	l.WriteString("Ein Dungeon pro Tag, ein Versuch pro Schlüssel.\nStirbst du, ist es vorbei. Gräber warten.\n\n")
	for i, it := range items {
		l.WriteString(game.MenuItem(it.t, it.d, i == md.sel, lw-4) + "\n")
	}
	status := "Bereit"
	switch r, found, _ := md.m.St.Run(md.p.Fingerprint, md.day); {
	case md.p.Guest():
		l.WriteString("\n" + dim.Render("Gast: unbegrenzt spielen, keine Rangliste."))
		status = "Gast"
	case found && r.Finished:
		l.WriteString(fmt.Sprintf("\nHeute gespielt: %d Punkte (%s)", r.Score, sanitize.Text(r.Cause, 30)))
		status = "Heute gespielt"
	case found:
		l.WriteString("\nHeute schon gespielt.")
		status = "Heute gespielt"
	}

	hero := append(portrait(heroSprite, false), center(sanitize.Text(md.p.Name, sanitize.NameMax), 24), center(dim.Render(status), 24))
	out := "\n" + lipgloss.JoinHorizontal(lipgloss.Top, game.Frame(l.String(), lw), "  ", box(24, hero, rgb{150, 110, 70}))
	if md.note != "" {
		out += "\n\n" + red.Render(md.note)
	}
	out += "\n\n" + yellow.Render("↑/↓") + dim.Render(" wählen   ") + yellow.Render("Enter") + dim.Render(": öffnen   q: zurück")
	return game.Center(out, md.w)
}

func (md *model) epitaphView() string {
	grave := dim.Render(strings.Join([]string{
		"    _______    ",
		"   /       \\   ",
		"  |  R.I.P  |  ",
		"  |         |  ",
		"__|_________|__",
	}, "\n"))
	body := bold.Render("Du bist gestorben.") + "\nTodesursache: " + sanitize.Text(md.g.Cause, 40) + "\n\n" +
		fmt.Sprintf("Botschaft für den Grabstein (max. %d Zeichen).\n", sanitize.MessageMax) +
		"Andere Spieler finden sie heute in diesem Dungeon.\n\n" +
		yellow.Render("> ") + md.in.String() + "▏"
	out := "\n" + lipgloss.JoinHorizontal(lipgloss.Top, grave, "  ", game.Frame(body, 62)) +
		"\n\n" + yellow.Render("Enter") + dim.Render(": bestätigen   Esc: ohne Botschaft")
	return game.Center(out, md.w)
}

func (md *model) resultView() string {
	g := md.g
	head, hc := "Du bist gefallen.", rgb{225, 70, 70}
	switch {
	case g.Won:
		head, hc = "Sieg! Der Dungeon ist bezwungen.", rgb{110, 220, 120}
	case g.Cause == "aufgegeben":
		head, hc = "Du hast aufgegeben.", rgb{190, 190, 200}
	}
	var b strings.Builder
	b.WriteString(fg(hc).Bold(true).Render(head) + "\n" + game.Rule(44) + "\n")
	fmt.Fprintf(&b, "Punkte    %s\nEbene     %d/%d\nAbschüsse %d\nGold      %d\n\n", yellow.Render(fmt.Sprint(g.Score())), g.Floor, Floors, g.Kills, g.Gold)
	b.WriteString(dim.Render("Zum Teilen:") + "\n\n" + g.ShareText())
	out := "\n" + game.Frame(b.String(), 50)
	if md.p.Guest() {
		out += "\n" + dim.Render("Gastlauf: nicht gespeichert.")
	}
	if md.note != "" {
		out += "\n" + red.Render(md.note)
	}
	out += "\n\n" + yellow.Render("Enter") + dim.Render(": weiter")
	return game.Center(out, md.w)
}

func (md *model) boardView() string {
	medal := [...]rgb{{255, 205, 60}, {200, 205, 215}, {205, 130, 70}}
	col := func(title string, es []store.Entry, withDay bool) string {
		var b strings.Builder
		b.WriteString(yellow.Render(title) + "\n" + game.Rule(34) + "\n")
		for i, e := range es {
			name := sanitize.Text(e.Name, sanitize.NameMax) // beim Anzeigen erneut säubern
			pad := strings.Repeat(" ", max(0, sanitize.NameMax-lipgloss.Width(name)))
			extra := fmt.Sprintf(" E%d", e.Floor)
			if withDay {
				extra = " " + e.Day[min(5, len(e.Day)):] // MM-TT
			}
			rank := fmt.Sprintf("%2d.", i+1)
			if i < len(medal) {
				rank = fg(medal[i]).Bold(true).Render(rank)
			}
			fmt.Fprintf(&b, "%s %s%s %5d%s\n", rank, name, pad, e.Score, extra)
		}
		if len(es) == 0 {
			b.WriteString(dim.Render("noch leer") + "\n")
		}
		return b.String()
	}
	l := game.Frame(col("Heute – "+md.day, md.boardDay, false), 39)
	r := game.Frame(col("Bestenliste", md.boardAll, true), 39)
	out := "\n" + lipgloss.JoinHorizontal(lipgloss.Top, l, " ", r)
	if md.note != "" {
		out += "\n" + red.Render(md.note)
	}
	return game.Center(out+"\n\n"+yellow.Render("Enter")+dim.Render(": zurück"), md.w)
}

func (md *model) playView() string {
	g := md.g
	wide := md.w >= panelMinCols
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  Ebene %d/%d  %s\n", bold.Render("Daily Dungeon"), dim.Render(g.Day), g.Floor, Floors,
		sanitize.Text(md.p.Name, sanitize.NameMax))

	if md.view3 {
		b.WriteString(md.view3D())
	} else {
		b.WriteString(md.mapView())
	}
	log := g.Msgs
	if len(log) > 3 {
		log = log[len(log)-3:]
	}
	for i := range 3 {
		if i < 3-len(log) {
			b.WriteByte('\n')
			continue
		}
		b.WriteString(log[i-(3-len(log))] + "\n")
	}
	if !wide { // im Panel stehen die Werte schon
		hp := fmt.Sprintf("LP %s %d/%d", hpBar(g.P.HP, g.P.MaxHP), g.P.HP, g.P.MaxHP)
		fmt.Fprintf(&b, "%s  Tränke %d  Angriff +%d  Rüstung +%d  Gold %d  Punkte %d\n", hp, g.P.Potions, g.P.Sword, g.P.Armor, g.Gold, g.Score())
	}
	switch {
	case md.confirm:
		b.WriteString(red.Render("Wirklich aufgeben? q nochmal drücken, andere Taste = weiter"))
	case md.view3:
		b.WriteString(dim.Render("Blick " + faceName[md.face] + "  ↑↓ gehen  ←→ drehen  Space schlagen  e Trank  v Karte  q Ende"))
	default:
		b.WriteString(dim.Render("Pfeile: bewegen  Space: schlagen  e: Trank  v: 3D  q: aufgeben"))
	}
	if wide {
		return lipgloss.JoinHorizontal(lipgloss.Top, b.String(), "  ", md.sidePanel())
	}
	return b.String()
}

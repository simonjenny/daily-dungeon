// Package game ist das Menügerüst: Titel → Name → Hauptmenü → Spielmodul.
// Es kennt weder SSH noch Details der Datenbank; Spielmodule sind einfache
// Bubble-Tea-Modelle hinter dem Interface Module.
package game

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"b65/dungeon/internal/sanitize"
	"b65/dungeon/internal/store"
)

const (
	MinCols, MinRows = 80, 24
	pasteMax         = 256 // mehr wird beim Einfügen nicht gelesen
)

// Player ist die Identität der Sitzung. Gäste haben keinen Fingerprint.
type Player struct {
	Fingerprint string
	Name        string
}

func (p Player) Guest() bool { return p.Fingerprint == "" }

// Module ist ein Spiel im Hauptmenü.
type Module interface {
	Title() string
	// New startet das Spiel. Das Modell meldet das Ende mit Done{}.
	New(p Player, w, h int) tea.Model
}

// Finalizer: optional; wird bei Trennung der Verbindung aufgerufen.
type Finalizer interface{ Finalize() }

// Done beendet ein Spielmodul und führt zurück ins Hauptmenü.
type Done struct{}

// Accounts ist die Spielerverwaltung (von store.Store erfüllt).
type Accounts interface {
	Player(fp string) (name string, found bool, err error)
	CreatePlayer(fp, name string) (string, error)
}

// Env enthält die Signale der SSH-Schicht.
type Env struct {
	Idle <-chan struct{} // Warnung vor Inaktivitäts-Trennung
	Done <-chan struct{} // Verbindung beendet
}

type screen int

const (
	scrTitle screen = iota
	scrName
	scrMenu
	scrPlay
)

type idleMsg struct{}

// App ist das Wurzelmodell.
type App struct {
	acc  Accounts
	mods []Module
	env  Env

	player Player
	known  bool // Schlüssel hat schon einen Namen
	w, h   int

	scr   screen
	sel   int
	in    Input
	note  string
	idle  bool
	child tea.Model
}

// NewApp erzeugt die App. fp == "" bedeutet Gast.
func NewApp(acc Accounts, mods []Module, fp string, env Env) *App {
	a := &App{acc: acc, mods: mods, env: env, player: Player{Fingerprint: fp}, in: Input{Max: sanitize.NameMax}}
	if fp == "" {
		a.player.Name = "Gast"
		return a
	}
	name, found, err := acc.Player(fp)
	switch {
	case err != nil:
		// Ohne Profil nicht weiterspielen, als Gast aber schon.
		a.note = "Profil konnte nicht geladen werden – du spielst als Gast."
		a.player = Player{Name: "Gast"}
	case found:
		a.known, a.player.Name = true, name
	}
	return a
}

func (a *App) Init() tea.Cmd { return a.waitIdle() }

// waitIdle wartet auf die Idle-Warnung, endet aber mit der Verbindung (kein Leak).
func (a *App) waitIdle() tea.Cmd {
	if a.env.Idle == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case <-a.env.Idle:
			return idleMsg{}
		case <-a.env.Done:
			return nil
		}
	}
}

// Finalize räumt nach dem Ende des Programms auf (idempotent, Kind-Module
// müssen selbst idempotent sein).
func (a *App) Finalize() {
	if f, ok := a.child.(Finalizer); ok {
		f.Finalize()
	}
}

func (a *App) tooSmall() bool { return a.w < MinCols || a.h < MinRows }

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = m.Width, m.Height
	case idleMsg:
		a.idle = true
		return a, a.waitIdle()
	case tea.KeyPressMsg:
		a.idle = false
		if m.String() == "ctrl+c" {
			return a, tea.Quit
		}
	case Done:
		if len(a.mods) == 1 { // ponytail: ohne Modulauswahl ist "Zurück" das Ende; Auswahl kommt mit dem zweiten Spiel
			return a, tea.Quit
		}
		a.child, a.scr = nil, scrMenu
		return a, nil
	}
	if a.tooSmall() {
		return a, nil
	}
	if a.scr == scrPlay && a.child != nil {
		var cmd tea.Cmd
		a.child, cmd = a.child.Update(msg)
		return a, cmd
	}
	switch m := msg.(type) {
	case tea.KeyPressMsg:
		return a.key(m)
	case tea.PasteMsg:
		if a.scr == scrName {
			a.in.Paste(m.Content)
		}
	}
	return a, nil
}

// toMenu geht zur Modulauswahl; mit nur einem Modul startet dieses direkt.
func (a *App) toMenu() (tea.Model, tea.Cmd) {
	a.scr = scrMenu
	if len(a.mods) != 1 {
		return a, nil
	}
	a.sel, a.child, a.scr = 0, a.mods[0].New(a.player, a.w, a.h), scrPlay
	return a, a.child.Init()
}

func (a *App) key(m tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	k := m.String()
	switch a.scr {
	case scrTitle:
		switch k {
		case "enter", "space":
			a.note = ""
			if a.player.Guest() || a.known {
				return a.toMenu()
			} else {
				a.scr = scrName
			}
		case "q", "esc":
			return a, tea.Quit
		}
	case scrName:
		if k == "esc" {
			return a, tea.Quit
		}
		if a.in.Key(m) {
			name, err := sanitize.Name(a.in.String())
			if err != nil {
				a.note = "Name: 3–16 Zeichen, mit Buchstabe oder Ziffer."
				break
			}
			got, err := a.acc.CreatePlayer(a.player.Fingerprint, name)
			switch {
			case errors.Is(err, store.ErrNameTaken):
				a.note = "Dieser Name ist schon vergeben."
			case err != nil:
				a.note = "Name konnte nicht gespeichert werden."
			default:
				a.player.Name, a.known, a.note = got, true, ""
				return a.toMenu()
			}
		}
	case scrMenu:
		n := len(a.mods) + 1 // + Beenden
		switch k {
		case "up", "k":
			a.sel = (a.sel + n - 1) % n
		case "down", "j":
			a.sel = (a.sel + 1) % n
		case "q", "esc":
			return a, tea.Quit
		case "enter", "space":
			if a.sel >= len(a.mods) {
				return a, tea.Quit
			}
			a.child = a.mods[a.sel].New(a.player, a.w, a.h)
			a.scr = scrPlay
			return a, a.child.Init()
		}
	}
	return a, nil
}

var (
	dim    = lipgloss.NewStyle().Faint(true)
	bold   = lipgloss.NewStyle().Bold(true)
	accent = lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Bold(true)
	warn   = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
)

func (a *App) View() tea.View {
	var v tea.View
	switch {
	case a.tooSmall():
		v = tea.NewView(fmt.Sprintf("Terminal vergrössern\n(mindestens %dx%d, aktuell %dx%d)", MinCols, MinRows, a.w, a.h))
	case a.scr == scrPlay && a.child != nil:
		v = a.child.View()
		v.SetContent(v.Content + a.banner())
	default:
		v = tea.NewView(a.body() + a.banner())
	}
	v.AltScreen = true
	v.WindowTitle = "Dungeon"
	return v
}

func (a *App) banner() string {
	if !a.idle {
		return ""
	}
	return "\n" + warn.Render("Inaktiv – du wirst in Kürze getrennt. Taste drücken zum Bleiben.")
}

// font: 5x5-Blockschrift nur für die Buchstaben des Titels.
var font = map[rune][5]string{
	'D': {"████ ", "█   █", "█   █", "█   █", "████ "},
	'U': {"█   █", "█   █", "█   █", "█   █", " ███ "},
	'N': {"█   █", "██  █", "█ █ █", "█  ██", "█   █"},
	'G': {" ████", "█    ", "█  ██", "█   █", " ███ "},
	'E': {"█████", "█    ", "████ ", "█    ", "█████"},
	'O': {" ███ ", "█   █", "█   █", "█   █", " ███ "},
}

// logo zeichnet "DUNGEON" in Blockschrift mit Farbverlauf (Glut: gelb oben, rot unten).
func logo() string {
	var b strings.Builder
	for row := range 5 {
		t := float64(row) / 4
		c := lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", 255, int(210-150*t), int(70-30*t)))
		var line strings.Builder
		for i, r := range "DUNGEON" {
			if i > 0 {
				line.WriteString(" ")
			}
			line.WriteString(font[r][row])
		}
		b.WriteString("  " + lipgloss.NewStyle().Foreground(c).Render(line.String()) + "\n")
	}
	return b.String() + "  " + dim.Render("─── D A I L Y ───  ein Dungeon pro Tag, ein Leben ───") + "\n"
}

func (a *App) body() string {
	var b strings.Builder
	note := func() {
		if a.note != "" {
			b.WriteString("\n  " + warn.Render(a.note) + "\n")
		}
	}
	switch a.scr {
	case scrTitle:
		b.WriteString("\n" + logo() + "\n")
		var msg string
		switch {
		case a.player.Guest():
			msg = "Du spielst als Gast: Fortschritt wird nicht gespeichert, keine Rangliste.\n" +
				dim.Render("Mit einem SSH-Schlüssel (ssh-keygen -t ed25519) wirst du erkannt.")
		case a.known:
			msg = "Willkommen zurück, " + bold.Render(a.player.Name) + "!"
		default:
			msg = "Neuer Schlüssel erkannt. Gleich wählst du einen Namen."
		}
		b.WriteString(Frame(msg, 60) + "\n")
		note()
		b.WriteString("\n  " + accent.Render("▶ Enter") + dim.Render(": weiter    q: beenden"))
	case scrName:
		b.WriteString("\n" + logo() + "\n")
		in := bold.Render("Wie sollen dich andere nennen?") + "\n" +
			dim.Render("3–16 Zeichen. Der Name gehört deinem SSH-Schlüssel.") + "\n\n" +
			accent.Render("> ") + a.in.String() + "▏"
		b.WriteString(Frame(in, 60) + "\n")
		note()
		b.WriteString("\n  " + accent.Render("▶ Enter") + dim.Render(": bestätigen    Esc: abbrechen"))
	case scrMenu:
		b.WriteString("\n  " + bold.Render("Hauptmenü") + dim.Render("  –  "+sanitize.Text(a.player.Name, sanitize.NameMax)) + "\n\n")
		for i, m := range a.mods {
			b.WriteString(cursor(i == a.sel) + m.Title() + "\n")
		}
		b.WriteString(cursor(a.sel == len(a.mods)) + "Beenden\n")
		note()
		b.WriteString("\n  " + dim.Render("↑/↓ wählen   Enter: öffnen   q: beenden"))
	}
	return Center(b.String(), a.w)
}

func cursor(on bool) string {
	if on {
		return accent.Render("  ▶ ")
	}
	return "    "
}

// Input ist ein minimales Textfeld (keine bubbles-Abhängigkeit).
type Input struct {
	Max  int // maximale Anzahl Zeichen
	text []rune
}

func (in *Input) String() string { return string(in.text) }

func (in *Input) add(s string) {
	for _, r := range s {
		if len(in.text) >= in.Max {
			return
		}
		if unicode.IsPrint(r) { // Steuerzeichen nie aufnehmen; den Rest erledigt der Sanitizer
			in.text = append(in.text, r)
		}
	}
}

// Paste fügt Text ein (begrenzt).
func (in *Input) Paste(s string) {
	if len(s) > pasteMax {
		s = s[:pasteMax]
	}
	in.add(s)
}

// Key verarbeitet eine Taste; true bei Enter.
func (in *Input) Key(m tea.KeyPressMsg) (submit bool) {
	switch m.String() {
	case "enter":
		return true
	case "backspace":
		if n := len(in.text); n > 0 {
			in.text = in.text[:n-1]
		}
	default:
		in.add(m.Key().Text)
	}
	return false
}

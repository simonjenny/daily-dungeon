package main

import (
	"io"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/ssh"
	"charm.land/wish/v2/bubbletea"

	"b65/dungeon/internal/game"
	"b65/dungeon/internal/identity"
	"b65/dungeon/internal/sshserver"
	"b65/dungeon/internal/store"

	_ "time/tzdata" // Zeitzonen eingebaut: im scratch/distroless-Image gibt es keine tzdata
)

// gameHandler verbindet SSH-Sitzung und Spiel. Nur hier treffen beide Welten
// aufeinander; internal/game kennt SSH nicht.
func gameHandler(st *store.Store, mods []game.Module, reg *identity.Registry, truecolor bool) ssh.Handler {
	return func(s ssh.Session) {
		ctx := s.Context()
		fp := sshserver.Fingerprint(ctx)
		if fp != "" {
			if !identity.Valid(fp) {
				_ = s.Exit(1) // sollte nie vorkommen; im Zweifel nicht spielen
				return
			}
			release, ok := reg.Acquire(fp)
			if !ok {
				_, _ = io.WriteString(s, "Mit diesem Schlüssel läuft schon eine Sitzung.\r\n")
				_ = s.Exit(1)
				return
			}
			defer release()
		}
		app := game.NewApp(st, mods, fp, game.Env{Idle: sshserver.IdleWarning(ctx), Done: ctx.Done()})
		defer app.Finalize() // auch bei Panic oder Verbindungsabbruch: offenen Run abschliessen

		bubbletea.Middleware(func(ssh.Session) (tea.Model, []tea.ProgramOption) {
			return app, nil
		})(func(ssh.Session) {})(colorSession(s, truecolor))
	}
}

// colorSession bietet Truecolor an, sobald das Terminal 256 Farben kann (die env-Anfrage des
// Clients wird ja abgelehnt, COLORTERM kommt also nie an). Alles andere bleibt bei wish:
// 256 Farben oder weniger, je nach TERM.
type colorSess struct {
	ssh.Session
	env []string
}

func colorSession(s ssh.Session, on bool) ssh.Session {
	pty, _, ok := s.Pty()
	if !on || !ok || !strings.Contains(pty.Term, "256color") {
		return s
	}
	return colorSess{s, append(s.Environ(), "COLORTERM=truecolor")}
}

func (c colorSess) Environ() []string { return c.env }

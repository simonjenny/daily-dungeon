package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"b65/dungeon/internal/game"
	"b65/dungeon/internal/game/daily"
	"b65/dungeon/internal/identity"
	"b65/dungeon/internal/sshserver"
	"b65/dungeon/internal/store"
)

// Vollständiger Durchlauf über echtes SSH: Verbindung → Name → Menü → Spiel → Ergebnis.

const testDay = "2026-12-21"

type app struct {
	addr string
	st   *store.Store
}

func startApp(t *testing.T) *app {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }
	mods := []game.Module{&daily.Module{St: st, Salt: []byte("e2e-salt-0123456789"), Loc: time.UTC, Now: now}}

	cfg := sshserver.DefaultConfig()
	cfg.HostKeyPath = filepath.Join(t.TempDir(), "host")
	cfg.HandshakeRate, cfg.HandshakeBurst = 1000, 1000
	cfg.Log = slog.New(slog.NewJSONHandler(io.Discard, nil))
	cfg.Handler = gameHandler(st, mods, identity.NewRegistry(), true)
	srv, err := sshserver.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &app{addr: ln.Addr().String(), st: st}
}

type term struct {
	sess *gossh.Session
	cl   *gossh.Client
	in   io.WriteCloser
	mu   sync.Mutex
	out  bytes.Buffer
}

func (tm *term) Write(p []byte) (int, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.out.Write(p)
}

func (tm *term) output() string {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.out.String()
}

func (tm *term) wait(t *testing.T, sub string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(tm.output(), sub) {
		if time.Now().After(deadline) {
			t.Fatalf("%q nicht gefunden in:\n%q", sub, tm.output())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (tm *term) send(t *testing.T, s string) {
	t.Helper()
	if _, err := io.WriteString(tm.in, s); err != nil {
		t.Fatal(err)
	}
}

func (a *app) connect(t *testing.T, signer gossh.Signer, cols, rows int) *term {
	t.Helper()
	auth := gossh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) { return nil, nil })
	if signer != nil {
		auth = gossh.PublicKeys(signer)
	}
	cl, err := gossh.Dial("tcp", a.addr, &gossh.ClientConfig{User: "x", Auth: []gossh.AuthMethod{auth},
		HostKeyCallback: gossh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.Close() })
	s, err := cl.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	tm := &term{sess: s, cl: cl}
	s.Stdout = tm
	if tm.in, err = s.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	if err := s.RequestPty("xterm-256color", rows, cols, gossh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Shell(); err != nil {
		t.Fatal(err)
	}
	return tm
}

func newSigner(t *testing.T) (gossh.Signer, string) {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	sg, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return sg, gossh.FingerprintSHA256(sg.PublicKey())
}

func TestFullFlowNewKey(t *testing.T) {
	a := startApp(t)
	sg, fp := newSigner(t)
	tm := a.connect(t, sg, 100, 30)

	tm.wait(t, "Neuer Schlüssel erkannt")
	tm.send(t, "\r")
	tm.wait(t, "Wie sollen dich andere nennen?")
	tm.send(t, "Ab\r") // zu kurz
	tm.wait(t, "3–16 Zeichen, mit Buchstabe")
	tm.send(t, "c\r")
	tm.wait(t, "Heute spielen") // ohne Modulauswahl direkt im Menü des Daily Dungeon
	tm.send(t, "\r")
	tm.wait(t, "Ebene 1/5")
	tm.send(t, "qq")
	tm.wait(t, "Du hast aufgegeben")

	name, found, _ := a.st.Player(fp)
	if !found || name != "Abc" {
		t.Fatalf("Spieler: %q %v", name, found)
	}
	r, found, _ := a.st.Run(fp, testDay)
	if !found || !r.Finished || r.Cause != "aufgegeben" {
		t.Fatalf("Run: %+v %v", r, found)
	}
	// Zweiter Versuch am gleichen Tag
	tm.send(t, "\r")
	tm.wait(t, "Heute gespielt")
	tm.send(t, "\r")
	tm.wait(t, "Heute schon gespielt. Morgen")
}

func TestDisconnectFinishesRun(t *testing.T) {
	a := startApp(t)
	sg, fp := newSigner(t)
	tm := a.connect(t, sg, 100, 30)
	tm.wait(t, "Neuer Schlüssel erkannt")
	tm.send(t, "\rZed\r")
	tm.wait(t, "Heute spielen") // ohne Modulauswahl direkt im Menü des Daily Dungeon
	tm.send(t, "\r")
	tm.wait(t, "Ebene 1/5")
	_ = tm.cl.Close() // hartes Trennen mitten im Spiel

	deadline := time.Now().Add(5 * time.Second)
	for {
		r, found, _ := a.st.Run(fp, testDay)
		if found && r.Finished {
			if r.Cause != "Verbindung getrennt" {
				t.Fatalf("Cause: %q", r.Cause)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Run nicht abgeschlossen: %+v %v", r, found)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestGuestAndSmallTerminal(t *testing.T) {
	a := startApp(t)
	tm := a.connect(t, nil, 100, 30)
	tm.wait(t, "Du spielst als Gast")
	tm.send(t, "\r")
	tm.wait(t, "Heute spielen")
	tm.send(t, "\r")
	tm.wait(t, "Ebene 1/5")
	if es, _ := a.st.Daily(testDay, 10); len(es) != 0 {
		t.Fatalf("Gast in Rangliste: %+v", es)
	}

	small := a.connect(t, nil, 60, 20)
	small.wait(t, "Terminal vergrössern")
}

func TestSecondSessionSameKeyRefused(t *testing.T) {
	a := startApp(t)
	sg, _ := newSigner(t)
	first := a.connect(t, sg, 100, 30)
	first.wait(t, "Neuer Schlüssel erkannt")
	second := a.connect(t, sg, 100, 30)
	second.wait(t, "läuft schon eine Sitzung")
}

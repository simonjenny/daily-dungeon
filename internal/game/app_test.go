package game

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"b65/dungeon/internal/store"
)

type fakeAcc struct{ taken bool }

func (f fakeAcc) Player(string) (string, bool, error) { return "", false, nil }
func (f fakeAcc) CreatePlayer(_, n string) (string, error) {
	if f.taken {
		return "", store.ErrNameTaken
	}
	return n, nil
}

func k(s string) tea.Msg {
	if s == "enter" {
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	return tea.KeyPressMsg{Code: rune(s[0]), Text: s}
}

const fp = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestInputLimitsAndControlChars(t *testing.T) {
	in := Input{Max: 5}
	in.Paste("ab\x1b[2J\x07cdefgh")
	if in.String() != "ab[2J" {
		t.Fatalf("%q", in.String())
	}
	if strings.ContainsAny(in.String(), "\x1b\x07") {
		t.Fatal("Steuerzeichen im Feld")
	}
	in = Input{Max: 10}
	in.Paste(strings.Repeat("x", 100000))
	if len(in.String()) > pasteMax {
		t.Fatal("Paste unbegrenzt")
	}
}

func TestNameTakenAndTooSmallAndIdle(t *testing.T) {
	idle := make(chan struct{}, 1)
	a := NewApp(fakeAcc{taken: true}, nil, fp, Env{Idle: idle, Done: make(chan struct{})})
	if !strings.Contains(a.View().Content, "Terminal vergrössern") { // Grösse noch 0x0
		t.Fatal("kleines Terminal nicht erkannt")
	}
	a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	a.Update(k("enter"))
	for _, r := range "Anna" {
		a.Update(k(string(r)))
	}
	a.Update(k("enter"))
	if !strings.Contains(a.View().Content, "schon vergeben") {
		t.Fatal(a.View().Content)
	}

	idle <- struct{}{}
	msg := a.Init()()
	a.Update(msg)
	if !strings.Contains(a.View().Content, "Inaktiv") {
		t.Fatal("Idle-Banner fehlt")
	}
	a.Update(k("x"))
	if strings.Contains(a.View().Content, "Inaktiv") {
		t.Fatal("Banner bleibt")
	}
}

func TestIdleCmdEndsWithConnection(t *testing.T) {
	done := make(chan struct{})
	a := NewApp(fakeAcc{}, nil, "", Env{Idle: make(chan struct{}), Done: done})
	res := make(chan tea.Msg)
	go func() { res <- a.Init()() }()
	close(done)
	select {
	case m := <-res:
		if m != nil {
			t.Fatalf("%v", m)
		}
	case <-time.After(time.Second):
		t.Fatal("Idle-Cmd hängt (Goroutine-Leak)")
	}
}

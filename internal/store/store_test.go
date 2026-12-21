package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"b65/dungeon/internal/sanitize"
)

var (
	fpA = "SHA256:" + strings.Repeat("A", 43)
	fpB = "SHA256:" + strings.Repeat("B", 43)
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestPlayerLifecycle(t *testing.T) {
	s := open(t)
	if _, found, err := s.Player(fpA); found || err != nil {
		t.Fatalf("neuer Key: found=%v err=%v", found, err)
	}
	if name, err := s.CreatePlayer(fpA, "Simon"); err != nil || name != "Simon" {
		t.Fatalf("CreatePlayer: %q %v", name, err)
	}
	if name, found, _ := s.Player(fpA); !found || name != "Simon" {
		t.Fatalf("Player: %q %v", name, found)
	}
	if _, err := s.CreatePlayer(fpA, "Anderer"); !errors.Is(err, ErrPlayerExists) {
		t.Fatalf("doppelter Key: %v", err)
	}
	if _, err := s.CreatePlayer(fpB, "sIMON"); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("Name case-insensitiv vergeben: %v", err)
	}
}

func TestNameIsSanitizedBeforeStoring(t *testing.T) {
	s := open(t)
	name, err := s.CreatePlayer(fpA, "\x1b[2J\u202eEvil\x07")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(name, "\x1b\x07\u202e") {
		t.Fatalf("Steuerzeichen gespeichert: %q", name)
	}
	if got, _, _ := s.Player(fpA); got != name {
		t.Fatalf("gespeichert %q, zurückgegeben %q", got, name)
	}
	for _, bad := range []string{"", "ab", "\x1b\x1b\x1b", "\u200b\u200b\u200b\u200b"} {
		if _, err := s.CreatePlayer(fpB, bad); !errors.Is(err, sanitize.ErrName) {
			t.Errorf("Name %q: %v", bad, err)
		}
	}
}

func TestInvalidFingerprintRejected(t *testing.T) {
	s := open(t)
	for _, fp := range []string{"", "x", "' OR 1=1 --", fpA + "'"} {
		if _, _, err := s.Player(fp); !errors.Is(err, ErrBadFingerprint) {
			t.Errorf("Player(%q): %v", fp, err)
		}
		if _, err := s.CreatePlayer(fp, "Simon"); !errors.Is(err, ErrBadFingerprint) {
			t.Errorf("CreatePlayer(%q): %v", fp, err)
		}
		if err := s.StartRun(fp, "2026-12-21"); !errors.Is(err, ErrBadFingerprint) {
			t.Errorf("StartRun(%q): %v", fp, err)
		}
	}
}

func TestSQLInjectionInNameIsInert(t *testing.T) {
	s := open(t)
	if _, err := s.CreatePlayer(fpA, "x'); DROP TABLE players;--"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.Player(fpA); !found || err != nil {
		t.Fatalf("Tabelle beschädigt? %v %v", found, err)
	}
}

func TestOneAttemptPerDay(t *testing.T) {
	s := open(t)
	if _, err := s.CreatePlayer(fpA, "Simon"); err != nil {
		t.Fatal(err)
	}
	if err := s.StartRun(fpA, "2026-12-21"); err != nil {
		t.Fatal(err)
	}
	if err := s.StartRun(fpA, "2026-12-21"); !errors.Is(err, ErrAlreadyPlayed) {
		t.Fatalf("zweiter Versuch: %v", err)
	}
	if err := s.StartRun(fpA, "2026-12-22"); err != nil {
		t.Fatalf("neuer Tag: %v", err)
	}
}

func TestStartRunRaceExactlyOneWins(t *testing.T) {
	s := open(t)
	if _, err := s.CreatePlayer(fpA, "Simon"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.StartRun(fpA, "2026-12-21") == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d Gewinner statt 1", wins)
	}
}

func TestRunNeedsPlayer(t *testing.T) {
	if err := open(t).StartRun(fpA, "2026-12-21"); err == nil {
		t.Fatal("Run ohne Spieler muss an der FK scheitern")
	}
}

func TestFinishRun(t *testing.T) {
	s := open(t)
	_, _ = s.CreatePlayer(fpA, "Simon")
	if err := s.FinishRun(fpA, "2026-12-21", 10, 2, "x"); !errors.Is(err, ErrNoOpenRun) {
		t.Fatalf("ohne Start: %v", err)
	}
	_ = s.StartRun(fpA, "2026-12-21")
	if err := s.FinishRun(fpA, "2026-12-21", 120, 3, "Ratte\x1b[31m"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(fpA, "2026-12-21", 999, 9, "Cheat"); !errors.Is(err, ErrNoOpenRun) {
		t.Fatalf("doppeltes Finish muss scheitern: %v", err)
	}
	var cause string
	var score int
	if err := s.db.QueryRow(`SELECT cause, score FROM runs WHERE fp = ?`, fpA).Scan(&cause, &score); err != nil {
		t.Fatal(err)
	}
	if score != 120 || strings.Contains(cause, "\x1b") {
		t.Fatalf("score=%d cause=%q", score, cause)
	}
}

func TestPersistsAndFileIs0600(t *testing.T) {
	p := filepath.Join(t.TempDir(), "game.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.CreatePlayer(fpA, "Simon")
	_ = s.StartRun(fpA, "2026-12-21")
	_ = s.Close()

	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if name, found, _ := s2.Player(fpA); !found || name != "Simon" {
		t.Fatalf("nach Neustart: %q %v", name, found)
	}
	if err := s2.StartRun(fpA, "2026-12-21"); !errors.Is(err, ErrAlreadyPlayed) {
		t.Fatalf("Tagesversuch nach Neustart: %v", err)
	}
	for _, f := range []string{p, p + "-wal"} {
		if st, err := os.Stat(f); err == nil && st.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s hat Rechte %v", f, st.Mode().Perm())
		}
	}
}

func TestLeaderboards(t *testing.T) {
	s := open(t)
	fps := []string{fpA, fpB, "SHA256:" + strings.Repeat("C", 43)}
	for i, n := range []string{"Anna", "Bert", "Cleo"} {
		if _, err := s.CreatePlayer(fps[i], n); err != nil {
			t.Fatal(err)
		}
	}
	play := func(fp, day string, score, floor int) {
		t.Helper()
		if err := s.StartRun(fp, day); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishRun(fp, day, score, floor, "x"); err != nil {
			t.Fatal(err)
		}
	}
	play(fpA, "2026-12-20", 300, 4)
	play(fpA, "2026-12-21", 100, 2)
	play(fpB, "2026-12-21", 150, 3)
	play(fps[2], "2026-12-21", 150, 4) // gleicher Score, tiefere Ebene -> vor Bert
	_ = s.StartRun(fpB, "2026-12-22")  // offener Run zählt nicht

	d, err := s.Daily("2026-12-21", 10)
	if err != nil || len(d) != 3 || d[0].Name != "Cleo" || d[1].Name != "Bert" || d[2].Name != "Anna" {
		t.Fatalf("daily: %+v %v", d, err)
	}
	if d, _ := s.Daily("2026-12-22", 10); len(d) != 0 {
		t.Fatalf("offene Runs in Rangliste: %+v", d)
	}
	a, err := s.AllTime(10)
	if err != nil || len(a) != 3 || a[0].Name != "Anna" || a[0].Score != 300 || a[0].Day != "2026-12-20" {
		t.Fatalf("alltime: %+v %v", a, err)
	}
	if a, _ := s.AllTime(1); len(a) != 1 {
		t.Fatalf("limit: %+v", a)
	}
	if a, _ := s.AllTime(1 << 30); len(a) > maxRows {
		t.Fatal("Limit nicht begrenzt")
	}
}

func TestTombstonesAndRun(t *testing.T) {
	s := open(t)
	_, _ = s.CreatePlayer(fpA, "Anna")
	_ = s.StartRun(fpA, "2026-12-21")
	if r, found, _ := s.Run(fpA, "2026-12-21"); !found || r.Finished {
		t.Fatalf("offener Run: %+v %v", r, found)
	}
	_ = s.FinishRun(fpA, "2026-12-21", 42, 2, "Ratte")
	if r, _, _ := s.Run(fpA, "2026-12-21"); !r.Finished || r.Score != 42 || r.Cause != "Ratte" {
		t.Fatalf("Run: %+v", r)
	}
	if _, found, _ := s.Run(fpA, "2026-12-22"); found {
		t.Fatal("fremder Tag")
	}
	tomb := Tombstone{FP: fpA, Day: "2026-12-21", Floor: 2, X: 5, Y: 6, Name: "An\x1b[2Jna", Message: "\x1b]0;x\x07" + strings.Repeat("ä", 200)}
	if err := s.AddTombstone(tomb); err != nil {
		t.Fatal(err)
	}
	if err := s.AddTombstone(tomb); err != nil { // zweiter wird ignoriert
		t.Fatal(err)
	}
	ts, err := s.Tombstones("2026-12-21", 2, 10)
	if err != nil || len(ts) != 1 {
		t.Fatalf("%+v %v", ts, err)
	}
	if strings.ContainsAny(ts[0].Name+ts[0].Message, "\x1b\x07") || len([]rune(ts[0].Message)) > sanitize.MessageMax {
		t.Fatalf("nicht sanitisiert: %+v", ts[0])
	}
	if ts, _ := s.Tombstones("2026-12-21", 1, 10); len(ts) != 0 {
		t.Fatal("falsche Ebene")
	}
	if err := s.AddTombstone(Tombstone{FP: "bad"}); !errors.Is(err, ErrBadFingerprint) {
		t.Fatalf("%v", err)
	}
}

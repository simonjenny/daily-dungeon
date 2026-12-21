package store

import (
	"database/sql"
	"errors"
	"time"

	"b65/dungeon/internal/identity"
	"b65/dungeon/internal/sanitize"
)

// maxRows begrenzt jede Listenabfrage (nie unbeschränkt Daten laden).
const maxRows = 100

// Run ist das Ergebnis eines Tagesversuchs.
type Run struct {
	Score, Floor int
	Cause        string
	Finished     bool
}

// Entry ist eine Zeile der Rangliste.
type Entry struct {
	Name         string
	Score, Floor int
	Day          string
}

// Tombstone ist der Grabstein eines gestorbenen Spielers im Tages-Dungeon.
type Tombstone struct {
	FP, Day       string
	Floor, X, Y   int
	Name, Message string
}

// Run liefert den Versuch von fp an diesem Tag.
func (s *Store) Run(fp, day string) (Run, bool, error) {
	if !identity.Valid(fp) {
		return Run{}, false, ErrBadFingerprint
	}
	var r Run
	err := s.getRun.QueryRow(fp, day).Scan(&r.Score, &r.Floor, &r.Cause, &r.Finished)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, false, nil
	}
	return r, err == nil, err
}

// AddTombstone speichert den Grabstein (einer pro Spieler und Tag).
// Name und Nachricht werden sanitisiert (Nachricht höchstens 60 Spalten).
func (s *Store) AddTombstone(t Tombstone) error {
	if !identity.Valid(t.FP) {
		return ErrBadFingerprint
	}
	name := sanitize.Text(t.Name, sanitize.NameMax)
	_, err := s.addTomb.Exec(t.FP, t.Day, t.Floor, t.X, t.Y, name, sanitize.Message(t.Message), time.Now().Unix())
	return err
}

// Tombstones liefert die ältesten Grabsteine eines Tages auf einer Ebene.
func (s *Store) Tombstones(day string, floor, limit int) ([]Tombstone, error) {
	rows, err := s.getTombs.Query(day, floor, min(max(limit, 0), maxRows))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tombstone
	for rows.Next() {
		t := Tombstone{Day: day}
		if err := rows.Scan(&t.Floor, &t.X, &t.Y, &t.Name, &t.Message); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func scanEntries(rows *sql.Rows, err error) ([]Entry, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Name, &e.Score, &e.Floor, &e.Day); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Daily: Top-Läufe eines Tages (nur abgeschlossene Runs echter Spieler).
func (s *Store) Daily(day string, limit int) ([]Entry, error) {
	return scanEntries(s.daily.Query(day, min(max(limit, 0), maxRows)))
}

// AllTime: bester Lauf pro Spieler, über alle Tage.
func (s *Store) AllTime(limit int) ([]Entry, error) {
	return scanEntries(s.allTime.Query(min(max(limit, 0), maxRows)))
}

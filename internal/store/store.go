// Package store: SQLite-Persistenz (modernc.org/sqlite, pure Go).
// Alle SQL-Statements sind beim Öffnen vorbereitet (Prepared Statements);
// es gibt keine String-Konkatenation mit Nutzerdaten. Namen und Texte werden
// vor dem Speichern sanitisiert, Fingerprints auf Format geprüft.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	_ "modernc.org/sqlite"

	"b65/dungeon/internal/identity"
	"b65/dungeon/internal/sanitize"
)

var (
	ErrBadFingerprint = errors.New("ungültiger Fingerprint")
	ErrNameTaken      = errors.New("name bereits vergeben")
	ErrPlayerExists   = errors.New("spieler existiert schon")
	ErrAlreadyPlayed  = errors.New("heute schon gespielt")
	ErrNoOpenRun      = errors.New("kein offener Run")
)

const schema = `
CREATE TABLE IF NOT EXISTS players (
	fp         TEXT PRIMARY KEY,
	name       TEXT NOT NULL UNIQUE COLLATE NOCASE,
	created_at INTEGER NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS runs (
	fp          TEXT NOT NULL REFERENCES players(fp),
	day         TEXT NOT NULL,
	started_at  INTEGER NOT NULL,
	finished_at INTEGER,
	score       INTEGER NOT NULL DEFAULT 0,
	floor       INTEGER NOT NULL DEFAULT 0,
	cause       TEXT NOT NULL DEFAULT '',
	UNIQUE (fp, day)
) STRICT;
CREATE TABLE IF NOT EXISTS tombstones (
	fp         TEXT NOT NULL REFERENCES players(fp),
	day        TEXT NOT NULL,
	floor      INTEGER NOT NULL,
	x          INTEGER NOT NULL,
	y          INTEGER NOT NULL,
	name       TEXT NOT NULL,
	message    TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (fp, day)
) STRICT;
CREATE INDEX IF NOT EXISTS tombstones_day_floor ON tombstones (day, floor, created_at);
CREATE INDEX IF NOT EXISTS runs_day_score ON runs (day, score DESC);`

const pragmas = "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"

// Store hält die DB und die vorbereiteten Statements.
type Store struct {
	db *sql.DB

	stmts []*sql.Stmt

	getPlayer, addPlayer, startRun, finishRun *sql.Stmt
	getRun, addTomb, getTombs, daily, allTime *sql.Stmt
	resetRun, resetTomb                       *sql.Stmt // nur für ResetDay (Entwicklung)
}

// Open öffnet (und erstellt mit 0600) die DB-Datei. ":memory:" für Tests.
func Open(path string) (*Store, error) {
	dsn := "file::memory:"
	if path != ":memory:" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		_ = f.Close()
		dsn = "file:" + path
	}
	db, err := sql.Open("sqlite", dsn+pragmas)
	if err != nil {
		return nil, err
	}
	// ponytail: eine Verbindung serialisiert alle Zugriffe (kein SQLITE_BUSY,
	// trivial korrekt). Bei Last auf Lese-Pool + einen Schreiber umstellen.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) init() error {
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	for _, p := range []struct {
		dst **sql.Stmt
		sql string
	}{
		{&s.getPlayer, `SELECT name FROM players WHERE fp = ?`},
		{&s.addPlayer, `INSERT INTO players (fp, name, created_at) VALUES (?, ?, ?)`},
		{&s.startRun, `INSERT INTO runs (fp, day, started_at) VALUES (?, ?, ?) ON CONFLICT (fp, day) DO NOTHING`},
		{&s.finishRun, `UPDATE runs SET finished_at = ?, score = ?, floor = ?, cause = ? WHERE fp = ? AND day = ? AND finished_at IS NULL`},
		{&s.resetRun, `DELETE FROM runs WHERE fp = ? AND day = ?`},
		{&s.resetTomb, `DELETE FROM tombstones WHERE fp = ? AND day = ?`},
		{&s.getRun, `SELECT score, floor, cause, finished_at IS NOT NULL FROM runs WHERE fp = ? AND day = ?`},
		{&s.addTomb, `INSERT INTO tombstones (fp, day, floor, x, y, name, message, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (fp, day) DO NOTHING`},
		{&s.getTombs, `SELECT floor, x, y, name, message FROM tombstones WHERE day = ? AND floor = ? ORDER BY created_at LIMIT ?`},
		{&s.daily, `SELECT p.name, r.score, r.floor, r.day FROM runs r JOIN players p ON p.fp = r.fp
			WHERE r.day = ? AND r.finished_at IS NOT NULL
			ORDER BY r.score DESC, r.floor DESC, r.finished_at LIMIT ?`},
		{&s.allTime, `SELECT p.name, r.score, r.floor, r.day FROM runs r JOIN players p ON p.fp = r.fp
			WHERE r.finished_at IS NOT NULL
			  AND r.score = (SELECT MAX(r2.score) FROM runs r2 WHERE r2.fp = r.fp AND r2.finished_at IS NOT NULL)
			GROUP BY r.fp ORDER BY r.score DESC, r.floor DESC, r.finished_at LIMIT ?`},
	} {
		st, err := s.db.Prepare(p.sql)
		if err != nil {
			return fmt.Errorf("prepare %q: %w", p.sql, err)
		}
		*p.dst = st
		s.stmts = append(s.stmts, st)
	}
	return nil
}

func (s *Store) Close() error {
	for _, st := range s.stmts {
		_ = st.Close()
	}
	return s.db.Close()
}

// Player liefert den Namen zu fp; found=false bei neuem Key.
func (s *Store) Player(fp string) (name string, found bool, err error) {
	if !identity.Valid(fp) {
		return "", false, ErrBadFingerprint
	}
	err = s.getPlayer.QueryRow(fp).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return name, err == nil, err
}

// CreatePlayer legt einen Spieler an. Der Name wird sanitisiert und geprüft;
// zurück kommt der tatsächlich gespeicherte Name.
func (s *Store) CreatePlayer(fp, name string) (string, error) {
	if !identity.Valid(fp) {
		return "", ErrBadFingerprint
	}
	clean, err := sanitize.Name(name)
	if err != nil {
		return "", err
	}
	if _, err := s.addPlayer.Exec(fp, clean, time.Now().Unix()); err != nil {
		// Welche UNIQUE-Regel? Primärschlüssel vs. Name unterscheiden ohne Fehlertext-Parsing.
		if _, found, _ := s.Player(fp); found {
			return "", ErrPlayerExists
		}
		return "", ErrNameTaken
	}
	return clean, nil
}

// StartRun reserviert den Tagesversuch. Atomar über UNIQUE(fp, day);
// ein abgebrochener (getrennter) Run zählt als gespielt (Permadeath).
func (s *Store) StartRun(fp, day string) error {
	if !identity.Valid(fp) {
		return ErrBadFingerprint
	}
	res, err := s.startRun.Exec(fp, day, time.Now().Unix())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAlreadyPlayed
	}
	return nil
}

// ResetDay entfernt Run und Grabstein eines Tages, damit derselbe Schlüssel nochmal spielen kann.
// Nur für DUNGEON_DEV_REPLAY (Entwicklung), nie im Normalbetrieb.
func (s *Store) ResetDay(fp, day string) error {
	if !identity.Valid(fp) {
		return ErrBadFingerprint
	}
	if _, err := s.resetTomb.Exec(fp, day); err != nil {
		return err
	}
	_, err := s.resetRun.Exec(fp, day)
	return err
}

// FinishRun schliesst den Run ab (einmalig). cause wird sanitisiert.
func (s *Store) FinishRun(fp, day string, score, floor int, cause string) error {
	if !identity.Valid(fp) {
		return ErrBadFingerprint
	}
	res, err := s.finishRun.Exec(time.Now().Unix(), score, floor, sanitize.Message(cause), fp, day)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoOpenRun
	}
	return nil
}

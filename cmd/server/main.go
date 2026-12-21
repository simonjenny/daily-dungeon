// Command server startet den SSH-Spielserver.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	charmlog "charm.land/log/v2"
	"charm.land/ssh"

	"b65/dungeon/internal/game"
	"b65/dungeon/internal/game/daily"
	"b65/dungeon/internal/identity"
	"b65/dungeon/internal/sshserver"
	"b65/dungeon/internal/store"
)

// loader liest Env-Variablen; ungültige Werte sind ein Startfehler
// (fail closed statt stillschweigend auf einen anderen Wert zu fallen).
type loader struct{ errs []error }

func (l *loader) get(key string, parse func(string) error) {
	if v, ok := os.LookupEnv(key); ok {
		if err := parse(v); err != nil {
			l.errs = append(l.errs, fmt.Errorf("%s=%q: %w", key, v, err))
		}
	}
}

func (l *loader) str(key string, dst *string) {
	l.get(key, func(v string) error { *dst = v; return nil })
}

func (l *loader) int(key string, dst *int) {
	l.get(key, func(v string) (err error) { *dst, err = strconv.Atoi(v); return })
}

func (l *loader) f64(key string, dst *float64) {
	l.get(key, func(v string) (err error) { *dst, err = strconv.ParseFloat(v, 64); return })
}

func (l *loader) dur(key string, dst *time.Duration) {
	l.get(key, func(v string) (err error) { *dst, err = time.ParseDuration(v); return })
}

func loadConfig() (sshserver.Config, slog.Level, error) {
	c := sshserver.DefaultConfig()
	level := slog.LevelInfo
	l := &loader{}
	l.str("DUNGEON_ADDR", &c.Addr)
	l.str("DUNGEON_HOST_KEY", &c.HostKeyPath)
	l.int("DUNGEON_MAX_CONNS", &c.MaxConns)
	l.int("DUNGEON_MAX_CONNS_PER_IP", &c.MaxConnsPerIP)
	l.f64("DUNGEON_HANDSHAKE_RATE", &c.HandshakeRate)
	l.f64("DUNGEON_HANDSHAKE_BURST", &c.HandshakeBurst)
	l.int("DUNGEON_MAX_AUTH_TRIES", &c.MaxAuthTries)
	l.int("DUNGEON_STRIKE_LIMIT", &c.StrikeLimit)
	l.dur("DUNGEON_STRIKE_WINDOW", &c.StrikeWindow)
	l.get("DUNGEON_BAN_STEPS", func(v string) (err error) { c.BanSteps, err = parseDurations(v); return })
	l.get("DUNGEON_ALLOW_IPS", func(v string) (err error) { c.AllowIPs, err = parsePrefixes(v); return })
	l.dur("DUNGEON_HANDSHAKE_TIMEOUT", &c.HandshakeTimeout)
	l.dur("DUNGEON_IDLE_TIMEOUT", &c.IdleTimeout)
	l.dur("DUNGEON_MAX_SESSION", &c.MaxSession)
	l.f64("DUNGEON_INPUT_RATE", &c.InputRate)
	l.f64("DUNGEON_INPUT_BURST", &c.InputBurst)
	l.get("DUNGEON_LOG_LEVEL", func(v string) error { return level.UnmarshalText([]byte(v)) })
	return c, level, errors.Join(l.errs...)
}

func main() {
	healthcheck := flag.Bool("healthcheck", false, "prüft, ob der Server lauscht, und beendet sich (ohne Shell nutzbar)")
	genSalt := flag.Bool("gen-salt", false, "gibt einen zufälligen Salt für DUNGEON_SEED_SALT aus und beendet sich")
	flag.Parse()
	if *genSalt {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(hex.EncodeToString(b))
		return
	}

	cfg, level, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Konfiguration:", err)
		os.Exit(2)
	}
	if *healthcheck {
		if err := sshserver.Healthcheck(cfg.Addr); err != nil {
			fmt.Fprintln(os.Stderr, "unhealthy:", err)
			os.Exit(1)
		}
		return
	}

	// Der Log-Event-Name steht im Feld "event".
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.MessageKey {
				a.Key = "event"
			}
			return a
		},
	}))
	cfg.Log = log
	quietCharmLog()

	salt, err := loadSalt()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Konfiguration:", err)
		os.Exit(2)
	}
	loc, err := loadLocation()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Konfiguration:", err)
		os.Exit(2)
	}
	dbPath := "/data/dungeon.db"
	if v := os.Getenv("DUNGEON_DB"); v != "" {
		dbPath = v
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		log.Error("store_failed", "err", err.Error())
		os.Exit(1)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		log.Error("store_failed", "err", err.Error())
		os.Exit(1)
	}
	defer st.Close()
	replay := os.Getenv("DUNGEON_DEV_REPLAY") == "1"
	if replay {
		log.Warn("dev_replay", "msg", "DUNGEON_DEV_REPLAY=1: unbegrenzte Versuche pro Tag. Nie in Produktion!")
	}
	mods := []game.Module{&daily.Module{St: st, Salt: salt, Loc: loc, Replay: replay}}
	cfg.Handler = gameHandler(st, mods, identity.NewRegistry(), os.Getenv("DUNGEON_COLORS") != "256")

	srv, err := sshserver.New(cfg)
	if err != nil {
		log.Error("start_failed", "err", err.Error())
		os.Exit(1)
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		log.Error("listen_failed", "err", err.Error())
		os.Exit(1)
	}
	log.Info("listening", "addr", ln.Addr().String())

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		log.Info("shutdown")
		_ = srv.Close() // ponytail: trennt laufende Sessions hart, kein Drain
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, ssh.ErrServerClosed) {
		log.Error("serve_failed", "err", err.Error())
		os.Exit(1)
	}
}

// loadSalt liest den geheimen Seed-Salt aus DUNGEON_SEED_SALT oder der Datei
// DUNGEON_SEED_SALT_FILE (z. B. Docker-Secret). Er wird nie geloggt.
func loadSalt() ([]byte, error) {
	v := os.Getenv("DUNGEON_SEED_SALT")
	if f := os.Getenv("DUNGEON_SEED_SALT_FILE"); v == "" && f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, errors.New("DUNGEON_SEED_SALT_FILE nicht lesbar")
		}
		v = string(b)
	}
	v = strings.TrimSpace(v)
	if len(v) < 16 {
		return nil, errors.New("DUNGEON_SEED_SALT (oder _FILE) fehlt oder ist kürzer als 16 Zeichen; erzeugen mit: server --gen-salt")
	}
	return []byte(v), nil
}

func loadLocation() (*time.Location, error) {
	name := os.Getenv("DUNGEON_TZ")
	if name == "" {
		name = "Europe/Zurich"
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("DUNGEON_TZ %q: %w", name, err)
	}
	return loc, nil
}

// quietCharmLog: wish/bubbletea loggen Fehler über charm.land/log als Klartext. Das geht als JSON
// auf stdout; "bubbletea: error writing to screen / flushing update: EOF" ist nur ein Client, der die Verbindung schliesst
// (session_end steht ohnehin im Log) und wird verworfen.
// ponytail: Schlüssel heisst hier "msg", nicht "event" wie bei unseren Logs.
func quietCharmLog() {
	charmlog.SetFormatter(charmlog.JSONFormatter)
	charmlog.SetReportTimestamp(true)
	charmlog.SetOutput(dropClientEOF{os.Stdout})
}

type dropClientEOF struct{ w *os.File }

func (d dropClientEOF) Write(p []byte) (int, error) {
	if m := string(p); strings.Contains(m, "bubbletea:") && strings.HasSuffix(strings.TrimSpace(m), `EOF"}`) {
		return len(p), nil
	}
	return d.w.Write(p)
}

// parseDurations liest eine Komma-Liste wie "15m,6h,24h"; leer schaltet Sperren aus.
func parseDurations(v string) ([]time.Duration, error) {
	var out []time.Duration
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		d, err := time.ParseDuration(f)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("ungültige Dauer %q", f)
		}
		out = append(out, d)
	}
	return out, nil
}

// parsePrefixes liest eine Komma-Liste aus IPs oder CIDRs ("203.0.113.7,2001:db8::/48").
func parsePrefixes(v string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		if p, err := netip.ParsePrefix(f); err == nil {
			out = append(out, p)
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil {
			return nil, fmt.Errorf("ungültige IP oder CIDR %q", f)
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}

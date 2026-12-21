// Package ratelimit enthält Token-Bucket, Verbindungszähler und das
// Pre-Handshake-Gate (Rate pro IP, Limits pro IP und global).
package ratelimit

import (
	"errors"
	"net/netip"
	"sync"
	"time"
)

// Bucket ist ein Token-Bucket. Der Nullwert ist nicht nutzbar, siehe NewBucket.
type Bucket struct {
	mu     sync.Mutex
	rate   float64 // Tokens pro Sekunde
	burst  float64
	tokens float64
	last   time.Time
	now    func() time.Time
}

func NewBucket(rate, burst float64) *Bucket {
	return newBucket(rate, burst, time.Now)
}

func newBucket(rate, burst float64, now func() time.Time) *Bucket {
	return &Bucket{rate: rate, burst: burst, tokens: burst, last: now(), now: now}
}

// Allow entnimmt n Tokens, falls vorhanden. Sonst false (nichts wird entnommen).
func (b *Bucket) Allow(n float64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.now()
	b.tokens = min(b.burst, b.tokens+t.Sub(b.last).Seconds()*b.rate)
	b.last = t
	if b.tokens < n {
		return false
	}
	b.tokens -= n
	return true
}

var (
	ErrRate      = errors.New("handshake rate limit")
	ErrPerIP     = errors.New("too many connections from ip")
	ErrGlobal    = errors.New("too many connections")
	ErrTableFull = errors.New("ip table full")
	ErrBanned    = errors.New("ip banned")
)

// GateConfig begrenzt neue Verbindungen, bevor ein Handshake stattfindet.
type GateConfig struct {
	MaxConns       int     // global
	MaxConnsPerIP  int     // pro IP (IPv6: pro /64)
	HandshakeRate  float64 // neue Verbindungen pro Sekunde und IP
	HandshakeBurst float64
	MaxEntries     int           // Obergrenze der IP-Tabelle
	EntryTTL       time.Duration // inaktive Einträge verfallen danach

	// Strikes und Sperren: StrikeLimit Strikes innerhalb von StrikeWindow führen zu
	// einer Sperre; BanSteps[i] ist die Dauer der (i+1). Sperre (die letzte Stufe
	// gilt für alle weiteren). Ohne StrikeLimit oder BanSteps ist das aus.
	StrikeLimit  int
	StrikeWindow time.Duration
	BanSteps     []time.Duration
	// Nach Ende einer Sperre merkt sich das Gate den Rückfall so lange (danach Stufe 1).
	BanMemory time.Duration
	// Nie gesperrt (zusätzlich zu Loopback). Rate und Limits gelten weiter.
	Allow []netip.Prefix
	// StrikeLoopback hebt die Loopback-Ausnahme auf. Nur für Tests, weil dort alle Clients
	// von 127.0.0.1 kommen; im Betrieb ist Loopback der Healthcheck.
	StrikeLoopback bool
	// Wird einmal pro neuer Sperre aufgerufen (unter dem Lock, nicht blockieren).
	OnBan func(ip netip.Addr, reason string, d time.Duration, level int)
}

type entry struct {
	bucket *Bucket
	conns  int
	seen   time.Time

	strikes   int
	windowEnd time.Time // Ende des aktuellen Strike-Fensters
	banUntil  time.Time
	level     int       // bisherige Sperren (Eskalation)
	keepUntil time.Time // Eintrag nicht verwerfen (Sperre + Rückfall-Gedächtnis)
}

// Gate ist threadsicher.
type Gate struct {
	cfg       GateConfig
	now       func() time.Time
	mu        sync.Mutex
	m         map[netip.Addr]*entry
	total     int
	lastPurge time.Time
}

func NewGate(cfg GateConfig) *Gate {
	return newGate(cfg, time.Now)
}

func newGate(cfg GateConfig, now func() time.Time) *Gate {
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = 100_000
	}
	if cfg.EntryTTL <= 0 {
		cfg.EntryTTL = 10 * time.Minute
	}
	if cfg.StrikeWindow <= 0 {
		cfg.StrikeWindow = 10 * time.Minute
	}
	if cfg.BanMemory <= 0 {
		cfg.BanMemory = 24 * time.Hour
	}
	return &Gate{cfg: cfg, now: now, m: map[netip.Addr]*entry{}}
}

// Key normalisiert eine IP: v4-mapped wird zu v4, IPv6 wird auf /64 aggregiert,
// damit Rotation innerhalb eines Präfixes die Limits nicht umgeht.
func Key(a netip.Addr) netip.Addr {
	a = a.Unmap().WithZone("")
	if a.Is6() {
		p, _ := a.Prefix(64)
		return p.Addr()
	}
	return a
}

// Admit prüft Rate und Limits. Bei Erfolg muss release aufgerufen werden, wenn
// die Verbindung endet (idempotent).
func (g *Gate) Admit(ip netip.Addr) (release func(), err error) {
	k := Key(ip)
	t := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()

	if t.Sub(g.lastPurge) > time.Second {
		g.purgeLocked(t)
	}
	e := g.m[k]
	if e == nil {
		if len(g.m) >= g.cfg.MaxEntries {
			return nil, ErrTableFull
		}
		e = &entry{bucket: newBucket(g.cfg.HandshakeRate, g.cfg.HandshakeBurst, g.now)}
		g.m[k] = e
	}
	e.seen = t
	// Gesperrte IPs fliegen vor allem anderen raus und kosten keinen Token.
	if t.Before(e.banUntil) {
		return nil, ErrBanned
	}
	// Rate zuerst: auch abgewiesene Versuche kosten einen Token.
	if !e.bucket.Allow(1) {
		g.strikeLocked(ip, e, "rate", t)
		return nil, ErrRate
	}
	if g.total >= g.cfg.MaxConns {
		return nil, ErrGlobal
	}
	if e.conns >= g.cfg.MaxConnsPerIP {
		return nil, ErrPerIP
	}
	e.conns++
	g.total++
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			e.conns--
			g.total--
		})
	}, nil
}

// Strike meldet ein auffälliges Verhalten der IP (Scanner-Signal). Genug Strikes
// im Fenster führen zu einer Sperre, die mit jedem Rückfall länger wird.
func (g *Gate) Strike(ip netip.Addr, reason string) {
	k := Key(ip)
	t := g.now()
	g.mu.Lock()
	defer g.mu.Unlock()
	e := g.m[k]
	if e == nil {
		if len(g.m) >= g.cfg.MaxEntries {
			return
		}
		e = &entry{bucket: newBucket(g.cfg.HandshakeRate, g.cfg.HandshakeBurst, g.now)}
		g.m[k] = e
	}
	e.seen = t
	g.strikeLocked(ip, e, reason, t)
}

func (g *Gate) exempt(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLoopback() {
		return !g.cfg.StrikeLoopback
	}
	for _, p := range g.cfg.Allow {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (g *Gate) strikeLocked(ip netip.Addr, e *entry, reason string, t time.Time) {
	if g.cfg.StrikeLimit <= 0 || len(g.cfg.BanSteps) == 0 || g.exempt(ip) || t.Before(e.banUntil) {
		return
	}
	if e.strikes == 0 || t.After(e.windowEnd) {
		e.strikes, e.windowEnd = 0, t.Add(g.cfg.StrikeWindow)
	}
	e.strikes++
	if e.strikes < g.cfg.StrikeLimit {
		return
	}
	d := g.cfg.BanSteps[min(e.level, len(g.cfg.BanSteps)-1)]
	e.level++
	e.strikes = 0
	e.banUntil = t.Add(d)
	e.keepUntil = e.banUntil.Add(g.cfg.BanMemory)
	if g.cfg.OnBan != nil {
		g.cfg.OnBan(ip, reason, d, e.level)
	}
}

// purgeLocked entfernt inaktive Einträge ohne offene Verbindungen.
// ponytail: O(n) pro Sekunde unter Lock, bei MaxEntries=100k unkritisch.
func (g *Gate) purgeLocked(t time.Time) {
	g.lastPurge = t
	for k, e := range g.m {
		if e.conns == 0 && t.Sub(e.seen) > g.cfg.EntryTTL && t.After(e.keepUntil) {
			delete(g.m, k)
		}
	}
}

// Conns liefert die Zahl offener Verbindungen (für Tests/Metriken).
func (g *Gate) Conns() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.total
}

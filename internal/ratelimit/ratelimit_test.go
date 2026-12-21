package ratelimit

import (
	"errors"
	"net/netip"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func TestBucketRefill(t *testing.T) {
	c := &clock{time.Unix(0, 0)}
	b := newBucket(10, 20, c.now)
	if !b.Allow(20) {
		t.Fatal("Burst muss erlaubt sein")
	}
	if b.Allow(1) {
		t.Fatal("leer, darf nichts erlauben")
	}
	c.t = c.t.Add(500 * time.Millisecond) // +5 Tokens
	if !b.Allow(5) || b.Allow(1) {
		t.Fatal("Refill falsch")
	}
	c.t = c.t.Add(time.Hour) // nie über Burst
	if b.Allow(21) {
		t.Fatal("Burst überschritten")
	}
}

func testGate(c *clock, cfg GateConfig) *Gate {
	if cfg.HandshakeRate == 0 {
		cfg.HandshakeRate, cfg.HandshakeBurst = 100, 100
	}
	return newGate(cfg, c.now)
}

func TestGateLimits(t *testing.T) {
	c := &clock{time.Unix(0, 0)}
	g := testGate(c, GateConfig{MaxConns: 3, MaxConnsPerIP: 2})
	a := netip.MustParseAddr("192.0.2.1")
	b := netip.MustParseAddr("192.0.2.2")
	r1, _ := g.Admit(a)
	if _, err := g.Admit(a); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Admit(a); !errors.Is(err, ErrPerIP) {
		t.Fatalf("want ErrPerIP, got %v", err)
	}
	if _, err := g.Admit(b); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Admit(b); !errors.Is(err, ErrGlobal) {
		t.Fatalf("want ErrGlobal, got %v", err)
	}
	r1()
	r1() // idempotent
	if g.Conns() != 2 {
		t.Fatalf("conns=%d", g.Conns())
	}
	if _, err := g.Admit(a); err != nil {
		t.Fatal("nach release wieder frei:", err)
	}
}

func TestGateHandshakeRate(t *testing.T) {
	c := &clock{time.Unix(0, 0)}
	g := testGate(c, GateConfig{MaxConns: 100, MaxConnsPerIP: 100, HandshakeRate: 1, HandshakeBurst: 2})
	ip := netip.MustParseAddr("192.0.2.1")
	for range 2 {
		rel, err := g.Admit(ip)
		if err != nil {
			t.Fatal(err)
		}
		rel()
	}
	if _, err := g.Admit(ip); !errors.Is(err, ErrRate) {
		t.Fatalf("want ErrRate, got %v", err)
	}
	c.t = c.t.Add(time.Second)
	if _, err := g.Admit(ip); err != nil {
		t.Fatal("nach Refill erlaubt:", err)
	}
}

func TestKeyAggregatesIPv6(t *testing.T) {
	a := Key(netip.MustParseAddr("2001:db8::1"))
	b := Key(netip.MustParseAddr("2001:db8::ffff:1"))
	c := Key(netip.MustParseAddr("2001:db8:0:1::1"))
	if a != b || a == c {
		t.Fatalf("/64-Aggregation falsch: %v %v %v", a, b, c)
	}
	if Key(netip.MustParseAddr("::ffff:192.0.2.1")) != netip.MustParseAddr("192.0.2.1") {
		t.Fatal("v4-mapped nicht normalisiert")
	}
}

func TestGateTableBoundedAndPurged(t *testing.T) {
	c := &clock{time.Unix(0, 0)}
	g := testGate(c, GateConfig{MaxConns: 100, MaxConnsPerIP: 100, MaxEntries: 2, EntryTTL: time.Minute})
	for _, s := range []string{"192.0.2.1", "192.0.2.2"} {
		rel, err := g.Admit(netip.MustParseAddr(s))
		if err != nil {
			t.Fatal(err)
		}
		rel()
	}
	if _, err := g.Admit(netip.MustParseAddr("192.0.2.3")); !errors.Is(err, ErrTableFull) {
		t.Fatalf("want ErrTableFull, got %v", err)
	}
	c.t = c.t.Add(2 * time.Minute) // Einträge verfallen
	if _, err := g.Admit(netip.MustParseAddr("192.0.2.3")); err != nil {
		t.Fatal("nach TTL wieder Platz:", err)
	}
}

func banGate(c *clock, bans *[]int) *Gate {
	return testGate(c, GateConfig{
		MaxConns: 100, MaxConnsPerIP: 100,
		StrikeLimit: 3, StrikeWindow: 10 * time.Minute,
		BanSteps:       []time.Duration{time.Minute, time.Hour},
		StrikeLoopback: true,
		OnBan: func(_ netip.Addr, _ string, _ time.Duration, level int) {
			*bans = append(*bans, level)
		},
	})
}

func strikeN(g *Gate, ip netip.Addr, n int) {
	for range n {
		g.Strike(ip, "test")
	}
}

func TestBanEscalatesAndExpires(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	var bans []int
	g := banGate(c, &bans)
	ip := netip.MustParseAddr("192.0.2.9")

	strikeN(g, ip, 2)
	if _, err := g.Admit(ip); err != nil {
		t.Fatalf("2 Strikes dürfen noch nicht sperren: %v", err)
	}
	strikeN(g, ip, 1)
	if _, err := g.Admit(ip); !errors.Is(err, ErrBanned) {
		t.Fatalf("3 Strikes müssen sperren, got %v", err)
	}
	c.t = c.t.Add(59 * time.Second)
	if _, err := g.Admit(ip); !errors.Is(err, ErrBanned) {
		t.Fatal("Sperre endet zu früh")
	}
	c.t = c.t.Add(2 * time.Second)
	if _, err := g.Admit(ip); err != nil {
		t.Fatalf("Sperre muss nach 1 Minute enden: %v", err)
	}
	// Rückfall: zweite Stufe = 1 Stunde.
	strikeN(g, ip, 3)
	c.t = c.t.Add(30 * time.Minute)
	if _, err := g.Admit(ip); !errors.Is(err, ErrBanned) {
		t.Fatal("zweite Sperre muss eine Stunde dauern")
	}
	// Weitere Rückfälle bleiben auf der letzten Stufe.
	c.t = c.t.Add(31 * time.Minute)
	strikeN(g, ip, 3)
	c.t = c.t.Add(59 * time.Minute)
	if _, err := g.Admit(ip); !errors.Is(err, ErrBanned) {
		t.Fatal("dritte Sperre muss wieder eine Stunde dauern")
	}
	if len(bans) != 3 || bans[0] != 1 || bans[2] != 3 {
		t.Fatalf("OnBan-Stufen: %v", bans)
	}
}

func TestStrikesExpireWithWindow(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	var bans []int
	g := banGate(c, &bans)
	ip := netip.MustParseAddr("192.0.2.9")
	strikeN(g, ip, 2)
	c.t = c.t.Add(11 * time.Minute)
	strikeN(g, ip, 2)
	if _, err := g.Admit(ip); err != nil {
		t.Fatalf("alte Strikes dürfen nicht zählen: %v", err)
	}
}

func TestBanMemoryForgetsAfterQuietPeriod(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	var bans []int
	g := banGate(c, &bans)
	ip := netip.MustParseAddr("192.0.2.9")
	strikeN(g, ip, 3)
	// Der Eintrag überlebt die Bereinigung (TTL 10 min), solange die Sperre und das Gedächtnis laufen.
	c.t = c.t.Add(12 * time.Hour)
	if _, err := g.Admit(netip.MustParseAddr("192.0.2.10")); err != nil { // löst purge aus
		t.Fatal(err)
	}
	strikeN(g, ip, 3)
	if len(bans) != 2 || bans[1] != 2 {
		t.Fatalf("Rückfall nach 12 h muss Stufe 2 sein: %v", bans)
	}
	// Nach Sperre + 24 h Ruhe wird alles vergessen.
	c.t = c.t.Add(30 * time.Hour)
	if _, err := g.Admit(netip.MustParseAddr("192.0.2.10")); err != nil {
		t.Fatal(err)
	}
	strikeN(g, ip, 3)
	if len(bans) != 3 || bans[2] != 1 {
		t.Fatalf("nach langer Ruhe muss es wieder Stufe 1 sein: %v", bans)
	}
}

func TestExemptIPsNeverBanned(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	var bans []int
	g := testGate(c, GateConfig{
		MaxConns: 100, MaxConnsPerIP: 100, StrikeLimit: 1,
		BanSteps: []time.Duration{time.Hour},
		Allow:    []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::7/128")},
		OnBan:    func(netip.Addr, string, time.Duration, int) { bans = append(bans, 1) },
	})
	for _, s := range []string{"203.0.113.5", "2001:db8::7", "127.0.0.1", "::1"} {
		ip := netip.MustParseAddr(s)
		strikeN(g, ip, 10)
		if _, err := g.Admit(ip); err != nil {
			t.Fatalf("%s darf nie gesperrt werden: %v", s, err)
		}
	}
	other := netip.MustParseAddr("203.0.114.5")
	g.Strike(other, "test")
	if _, err := g.Admit(other); !errors.Is(err, ErrBanned) {
		t.Fatal("IP ausserhalb der Allowlist muss gesperrt werden")
	}
	if len(bans) != 1 {
		t.Fatalf("OnBan nur für die fremde IP: %d", len(bans))
	}
}

func TestRateLimitViolationsBan(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	var bans []int
	g := testGate(c, GateConfig{
		MaxConns: 100, MaxConnsPerIP: 100, HandshakeRate: 0.001, HandshakeBurst: 2,
		StrikeLimit: 3, BanSteps: []time.Duration{time.Hour}, StrikeLoopback: true,
		OnBan: func(_ netip.Addr, _ string, _ time.Duration, l int) { bans = append(bans, l) },
	})
	ip := netip.MustParseAddr("192.0.2.9")
	for range 2 { // Burst
		if _, err := g.Admit(ip); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		if _, err := g.Admit(ip); !errors.Is(err, ErrRate) {
			t.Fatalf("Versuch %d: erwartet ErrRate, got %v", i, err)
		}
	}
	if _, err := g.Admit(ip); !errors.Is(err, ErrBanned) || len(bans) != 1 {
		t.Fatalf("Rate-Verstösse müssen sperren: bans=%v", bans)
	}
}

func TestBannedIPsStayBoundedByTable(t *testing.T) {
	c := &clock{time.Unix(1000, 0)}
	var bans []int
	g := banGate(c, &bans)
	g.cfg.MaxEntries = 10
	for i := range 1000 {
		g.Strike(netip.AddrFrom4([4]byte{198, 51, byte(i / 256), byte(i)}), "test")
	}
	g.mu.Lock()
	n := len(g.m)
	g.mu.Unlock()
	if n > 10 {
		t.Fatalf("Tabelle wächst über die Obergrenze: %d", n)
	}
}

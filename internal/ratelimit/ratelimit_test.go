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

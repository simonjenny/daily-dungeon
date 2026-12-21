package sshserver

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"b65/dungeon/internal/ratelimit"
)

// gateListener lässt Verbindungen erst nach dem Gate (Rate, Limits) durch.
// Abgewiesene TCP-Verbindungen werden sofort geschlossen, ohne Handshake.
type gateListener struct {
	net.Listener
	s *Server
}

func (l gateListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ip := addrIP(c.RemoteAddr())
		release, err := l.s.gate.Admit(ip)
		if err != nil {
			_ = c.Close()
			// Gesperrte IPs fliegen still raus: Die Sperre selbst steht im Log (ip_banned).
			if !errors.Is(err, ratelimit.ErrBanned) {
				l.s.logLimit(ip, err)
			}
			continue
		}
		l.s.log.Log(context.Background(), connLevel(ip), "connect", "ip", ip.String())
		return &gateConn{Conn: c, release: release, ip: ip, s: l.s, start: time.Now()}, nil
	}
}

type gateConn struct {
	net.Conn
	once    sync.Once
	release func()
	ip      netip.Addr
	s       *Server
	start   time.Time
}

func (c *gateConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		c.release()
		c.s.log.Log(context.Background(), connLevel(c.ip), "disconnect", "ip", c.ip.String(), "duration_ms", time.Since(c.start).Milliseconds())
	})
	return err
}

// connLevel: Verbindungen von Loopback sind der Healthcheck im Container (alle 30 s)
// und gehören nicht in die Info-Logs. Echte Spieler kommen nie von 127.0.0.1.
func connLevel(ip netip.Addr) slog.Level {
	if ip.IsLoopback() {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

func addrIP(a net.Addr) netip.Addr {
	if a == nil {
		return netip.Addr{}
	}
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

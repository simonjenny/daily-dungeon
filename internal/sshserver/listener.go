package sshserver

import (
	"net"
	"net/netip"
	"sync"
	"time"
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
			l.s.logLimit(ip, err)
			continue
		}
		l.s.log.Info("connect", "ip", ip.String())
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
		c.s.log.Info("disconnect", "ip", c.ip.String(), "duration_ms", time.Since(c.start).Milliseconds())
	})
	return err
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

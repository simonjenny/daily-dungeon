package sshserver

import (
	"io"
	"sync/atomic"
	"time"

	"charm.land/ssh"
	gossh "golang.org/x/crypto/ssh"

	"b65/dungeon/internal/ratelimit"
	"b65/dungeon/internal/sanitize"
)

const (
	MinCols, MaxCols = 20, 300
	MinRows, MaxRows = 10, 100

	maxRejectsPerSession = 16 // danach wird die Verbindung getrennt (Scanner)
	maxLoggedRejects     = 8
	maxFloodStrikes      = 50
	idleWarnBefore       = time.Minute
)

type ctxKey int

const (
	keySession ctxKey = iota
	keyIdleWarn
)

// ClampSize klemmt Terminalgrössen auf den erlaubten Bereich.
func ClampSize(cols, rows uint32) (uint32, uint32) {
	return min(max(cols, MinCols), MaxCols), min(max(rows, MinRows), MaxRows)
}

// IdleWarning liefert einen Kanal, der signalisiert, dass die Session bald
// wegen Inaktivität getrennt wird (für die Anzeige im Spiel).
func IdleWarning(ctx ssh.Context) <-chan struct{} {
	c, _ := ctx.Value(keyIdleWarn).(<-chan struct{})
	return c
}

// Fingerprint liefert den SHA256-Fingerprint des Client-Keys, "" bei Gästen.
func Fingerprint(ctx ssh.Context) string {
	if pk, ok := ctx.Value(ssh.ContextKeyPublicKey).(ssh.PublicKey); ok && pk != nil {
		return gossh.FingerprintSHA256(pk)
	}
	return ""
}

// sessionHandler ersetzt den Default-Handler des Forks: Er lässt nur genau
// einen Session-Channel pro Verbindung zu und schaltet einen Request-Filter
// vor die Default-Logik (die z.B. env und Agent-Forwarding akzeptieren würde).
func (s *Server) sessionHandler(srv *ssh.Server, conn *gossh.ServerConn, nc gossh.NewChannel, ctx ssh.Context) {
	ctx.Lock()
	first := ctx.Value(keySession) == nil
	if first {
		ctx.SetValue(keySession, true)
	}
	ctx.Unlock()
	if !first {
		s.log.Warn("channel_rejected", "ip", addrIP(conn.RemoteAddr()).String(), "fp", Fingerprint(ctx), "type", "session", "reason", "second session")
		_ = nc.Reject(gossh.ResourceShortage, "eine Session pro Verbindung")
		return
	}
	ssh.DefaultSessionHandler(srv, conn, &filteredChan{NewChannel: nc, s: s, ctx: ctx, conn: conn}, ctx)
}

// rejectChannel lehnt jeden Channel-Typ ausser "session" ab und loggt ihn.
func (s *Server) rejectChannel(_ *ssh.Server, conn *gossh.ServerConn, nc gossh.NewChannel, ctx ssh.Context) {
	s.log.Warn("channel_rejected", "ip", addrIP(conn.RemoteAddr()).String(), "fp", Fingerprint(ctx), "type", trunc(nc.ChannelType()))
	s.gate.Strike(addrIP(conn.RemoteAddr()), "channel:"+trunc(nc.ChannelType()))
	_ = nc.Reject(gossh.Prohibited, "nicht erlaubt")
}

// rejectGlobal lehnt alle globalen Requests ab (tcpip-forward usw.).
func (s *Server) rejectGlobal(ctx ssh.Context, _ *ssh.Server, req *gossh.Request) (bool, []byte) {
	// OpenSSH-Clients senden diese legitim, kein Scanner-Signal.
	if req.Type != "keepalive@openssh.com" && req.Type != "no-more-sessions@openssh.com" {
		s.log.Warn("request_rejected", "ip", addrIP(ctx.RemoteAddr()).String(), "fp", Fingerprint(ctx), "scope", "global", "type", trunc(req.Type))
		s.gate.Strike(addrIP(ctx.RemoteAddr()), "global:"+trunc(req.Type))
	}
	return false, nil
}

type filteredChan struct {
	gossh.NewChannel
	s    *Server
	ctx  ssh.Context
	conn *gossh.ServerConn
}

func (f *filteredChan) Accept() (gossh.Channel, <-chan *gossh.Request, error) {
	ch, reqs, err := f.NewChannel.Accept()
	if err != nil {
		return nil, nil, err
	}
	cfg := f.s.cfg
	ic := &inputChannel{
		Channel: ch,
		f:       f,
		bucket:  ratelimit.NewBucket(cfg.InputRate, cfg.InputBurst),
	}
	ic.last.Store(time.Now().UnixNano())
	warn := make(chan struct{}, 1)
	f.ctx.Lock()
	f.ctx.SetValue(keyIdleWarn, (<-chan struct{})(warn))
	f.ctx.Unlock()

	out := make(chan *gossh.Request)
	go f.filter(reqs, out)
	if cfg.IdleTimeout > 0 {
		go f.watchIdle(ic, warn)
	}
	return ic, out, nil
}

func (f *filteredChan) logAttrs() []any {
	return []any{"ip", addrIP(f.conn.RemoteAddr()).String(), "fp", Fingerprint(f.ctx)}
}

// filter lässt nur pty-req, window-change und shell durch (mit geklemmten
// Werten). Es MUSS reqs bis zum Ende leeren, sonst blockiert die Read-Loop
// der Verbindung.
func (f *filteredChan) filter(reqs <-chan *gossh.Request, out chan<- *gossh.Request) {
	defer close(out)
	winLimit := ratelimit.NewBucket(5, 10) // window-change pro Sekunde
	rejected := 0
	reject := func(req *gossh.Request, reason string) {
		rejected++
		if rejected <= maxLoggedRejects {
			f.s.log.Warn("request_rejected", append(f.logAttrs(), "scope", "session", "type", trunc(req.Type), "reason", reason)...)
		}
		_ = req.Reply(false, nil)
		// exec/subsystem sendet kein normaler Client ungefragt. env und Agent-Forwarding
		// schon (SendEnv, ForwardAgent), die zählen deshalb nicht.
		if req.Type == "exec" || req.Type == "subsystem" {
			f.s.gate.Strike(addrIP(f.conn.RemoteAddr()), "request:"+req.Type)
		}
		if rejected == maxRejectsPerSession {
			f.s.log.Warn("scanner_disconnect", f.logAttrs()...)
			f.s.gate.Strike(addrIP(f.conn.RemoteAddr()), "request_flood")
			_ = f.conn.Close()
		}
	}
	for req := range reqs {
		switch req.Type {
		case "pty-req":
			var p struct {
				Term                 string
				Cols, Rows, Wpx, Hpx uint32
				Modes                string
			}
			if gossh.Unmarshal(req.Payload, &p) != nil {
				reject(req, "malformed")
				continue
			}
			p.Cols, p.Rows = ClampSize(p.Cols, p.Rows)
			p.Wpx, p.Hpx = 0, 0
			p.Term = cleanTerm(p.Term)
			p.Modes = "\x00" // TTY_OP_END: Terminal-Modes werden ignoriert
			req.Payload = gossh.Marshal(&p)
		case "window-change":
			if !winLimit.Allow(1) {
				_ = req.Reply(false, nil)
				continue
			}
			var w struct{ Cols, Rows, Wpx, Hpx uint32 }
			if gossh.Unmarshal(req.Payload, &w) != nil {
				reject(req, "malformed")
				continue
			}
			w.Cols, w.Rows = ClampSize(w.Cols, w.Rows)
			w.Wpx, w.Hpx = 0, 0
			req.Payload = gossh.Marshal(&w)
		case "shell":
		default:
			reject(req, "not allowed")
			continue
		}
		select {
		case out <- req:
		case <-f.ctx.Done():
			_ = req.Reply(false, nil)
		}
	}
}

func (f *filteredChan) watchIdle(ic *inputChannel, warn chan<- struct{}) {
	timeout := f.s.cfg.IdleTimeout
	before := min(idleWarnBefore, timeout/4)
	t := time.NewTicker(max(timeout/100, 10*time.Millisecond)) // ponytail: Auflösung 1% des Timeouts
	defer t.Stop()
	warned := false
	for {
		select {
		case <-f.ctx.Done():
			return
		case <-t.C:
			idle := time.Since(time.Unix(0, ic.last.Load()))
			switch {
			case idle >= timeout:
				f.s.log.Info("idle_timeout", f.logAttrs()...)
				_ = f.conn.Close()
				return
			case idle >= timeout-before && !warned:
				warned = true
				select {
				case warn <- struct{}{}:
				default:
				}
			case idle < timeout-before:
				warned = false
			}
		}
	}
}

// inputChannel drosselt Input pro Session. Überschüssige Bytes werden
// verworfen; bei anhaltender Überschreitung wird die Verbindung getrennt.
type inputChannel struct {
	gossh.Channel
	f       *filteredChan
	bucket  *ratelimit.Bucket
	strikes int // nur vom Reader-Goroutine genutzt
	last    atomic.Int64
}

func (c *inputChannel) Read(p []byte) (int, error) {
	for {
		n, err := c.Channel.Read(p)
		if n > 0 {
			if c.bucket.Allow(float64(n)) {
				c.last.Store(time.Now().UnixNano())
				c.strikes = max(0, c.strikes-1)
				return n, err
			}
			c.strikes++
			if c.strikes >= maxFloodStrikes {
				c.f.s.log.Warn("input_flood", c.f.logAttrs()...)
				_ = c.f.conn.Close()
				return 0, io.EOF
			}
			if err == nil {
				continue // Bytes verworfen
			}
		}
		return 0, err
	}
}

// cleanTerm lässt nur kurze, harmlose TERM-Werte durch.
func cleanTerm(t string) string {
	if len(t) == 0 || len(t) > 32 {
		return "xterm"
	}
	for _, r := range t {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == '+') {
			return "xterm"
		}
	}
	return t
}

// trunc kürzt Client-kontrollierte Strings fürs Log (JSON-Encoding escaped
// Steuerzeichen; der Sanitizer-Schritt ersetzt das später).
func trunc(s string) string { return sanitize.Log(s) }

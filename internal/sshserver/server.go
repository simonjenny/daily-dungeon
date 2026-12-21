package sshserver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"charm.land/ssh"
	gossh "golang.org/x/crypto/ssh"

	"b65/dungeon/internal/ratelimit"
)

type Server struct {
	cfg  Config
	srv  *ssh.Server
	gate *ratelimit.Gate
	log  *slog.Logger

	limMu   sync.Mutex
	limLast time.Time
	limN    int
}

func New(cfg Config) (*Server, error) {
	if cfg.Handler == nil {
		return nil, errors.New("sshserver: Handler fehlt")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	signer, err := LoadOrCreateHostKey(cfg.HostKeyPath)
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg,
		log: cfg.Log,
		gate: ratelimit.NewGate(ratelimit.GateConfig{
			MaxConns:       cfg.MaxConns,
			MaxConnsPerIP:  cfg.MaxConnsPerIP,
			HandshakeRate:  cfg.HandshakeRate,
			HandshakeBurst: cfg.HandshakeBurst,
			StrikeLimit:    cfg.StrikeLimit,
			StrikeWindow:   cfg.StrikeWindow,
			BanSteps:       cfg.BanSteps,
			Allow:          cfg.AllowIPs,
			StrikeLoopback: cfg.StrikeLoopback,
			OnBan: func(ip netip.Addr, reason string, d time.Duration, level int) {
				cfg.Log.Warn("ip_banned", "ip", ip.String(), "reason", reason, "duration_s", int(d.Seconds()), "level", level)
			},
		}),
	}
	s.srv = &ssh.Server{
		Addr:             cfg.Addr,
		Version:          "game", // neutral, keine Versionsdetails
		HostSigners:      []ssh.Signer{signer},
		Handler:          s.wrap(cfg.Handler),
		HandshakeTimeout: cfg.HandshakeTimeout,
		MaxTimeout:       cfg.MaxSession,
		// Jeder Key ist ein gültiger Account (Fingerprint = ID), Gäste kommen
		// per keyboard-interactive ohne Fragen. PasswordHandler bleibt nil,
		// Passwort-Auth wird also nicht angeboten.
		PublicKeyHandler: func(ssh.Context, ssh.PublicKey) bool { return true },
		KeyboardInteractiveHandler: func(ssh.Context, gossh.KeyboardInteractiveChallenge) bool {
			return true
		},
		ServerConfigCallback: func(ssh.Context) *gossh.ServerConfig {
			return &gossh.ServerConfig{
				MaxAuthTries: cfg.MaxAuthTries,
				Config: gossh.Config{
					KeyExchanges: []string{gossh.KeyExchangeMLKEM768X25519, gossh.KeyExchangeCurve25519, "curve25519-sha256@libssh.org"},
					Ciphers:      []string{"chacha20-poly1305@openssh.com", gossh.CipherAES256GCM, gossh.CipherAES128GCM},
					MACs:         []string{"hmac-sha2-256-etm@openssh.com", "hmac-sha2-512-etm@openssh.com"},
				},
				PublicKeyAuthAlgorithms: []string{
					gossh.KeyAlgoED25519, gossh.KeyAlgoECDSA256, gossh.KeyAlgoECDSA384, gossh.KeyAlgoECDSA521,
					gossh.KeyAlgoRSASHA256, gossh.KeyAlgoRSASHA512,
				},
			}
		},
		ChannelHandlers: map[string]ssh.ChannelHandler{
			"session": s.sessionHandler,
			"default": s.rejectChannel,
		},
		RequestHandlers: map[string]ssh.RequestHandler{"default": s.rejectGlobal},
		ConnectionFailedCallback: func(c net.Conn, err error) {
			ip := addrIP(c.RemoteAddr())
			s.log.Log(context.Background(), connLevel(ip), "handshake_failed", "ip", ip.String(), "err", trunc(err.Error()))
			s.gate.Strike(ip, "handshake_failed")
		},
	}
	return s, nil
}

// Serve nimmt Verbindungen über das Gate an. Gibt immer einen Fehler zurück.
func (s *Server) Serve(l net.Listener) error { return s.srv.Serve(gateListener{l, s}) }

func (s *Server) Close() error { return s.srv.Close() }

func (s *Server) Shutdown(ctx context.Context) error { return s.srv.Shutdown(ctx) }

// wrap erzwingt ein PTY und loggt Session-Start/-Ende.
func (s *Server) wrap(next ssh.Handler) ssh.Handler {
	return func(sess ssh.Session) {
		start := time.Now()
		fp := Fingerprint(sess.Context())
		attrs := []any{"ip", addrIP(sess.RemoteAddr()).String(), "fp", fp}
		auth := "keyboard-interactive"
		if fp != "" {
			auth = "publickey"
		}
		if _, _, ok := sess.Pty(); !ok {
			s.log.Info("no_pty", attrs...)
			_, _ = io.WriteString(sess, "Bitte mit `ssh -t` verbinden (ein Terminal ist erforderlich).\r\n")
			_ = sess.Exit(1)
			return
		}
		s.log.Info("session_start", append(attrs, "auth", auth)...)
		defer func() {
			// Ein Fehler im Spiel darf nur diese Sitzung beenden, nicht den Prozess.
			if r := recover(); r != nil {
				s.log.Error("panic", append(attrs, "value", trunc(fmt.Sprint(r)))...)
				_ = sess.Exit(1)
			}
		}()
		next(sess)
		s.log.Info("session_end", append(attrs, "duration_ms", time.Since(start).Milliseconds())...)
	}
}

// logLimit loggt abgewiesene Verbindungen höchstens einmal pro Sekunde
// (mit Zähler), damit eine Scanner-Flut nicht das Log flutet.
func (s *Server) logLimit(ip netip.Addr, err error) {
	s.limMu.Lock()
	s.limN++
	if time.Since(s.limLast) < time.Second {
		s.limMu.Unlock()
		return
	}
	n := s.limN
	s.limN, s.limLast = 0, time.Now()
	s.limMu.Unlock()
	s.log.Warn("rate_limit", "ip", ip.String(), "reason", err.Error(), "rejected_since_last_log", n)
}

// Healthcheck prüft ohne Shell, ob der Server lauscht und ein SSH-Banner sendet.
func Healthcheck(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 3*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(line, "SSH-2.0-") {
		return fmt.Errorf("kein SSH-Banner: %q", trunc(line))
	}
	return nil
}

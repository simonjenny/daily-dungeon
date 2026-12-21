// Package sshserver ist der gehärtete SSH-Server: keine Shell, nur ein
// PTY-Session-Channel mit fester Request-Allowlist.
package sshserver

import (
	"log/slog"
	"net/netip"
	"time"

	"charm.land/ssh"
)

// Config enthält alle Limits. DefaultConfig liefert sichere Defaults.
type Config struct {
	Addr        string
	HostKeyPath string

	MaxConns      int
	MaxConnsPerIP int
	// Neue Verbindungen pro Sekunde und IP (Token-Bucket, vor dem Handshake).
	HandshakeRate  float64
	HandshakeBurst float64
	MaxAuthTries   int

	// Strikes (fehlgeschlagene Handshakes, exec/subsystem/Forwarding-Versuche,
	// Rate-Limit-Verstösse) führen zu Sperren, die bei Rückfall länger werden.
	StrikeLimit  int
	StrikeWindow time.Duration
	BanSteps     []time.Duration
	// Nie gesperrt (zusätzlich zu Loopback), z.B. die eigene IP.
	AllowIPs []netip.Prefix
	// StrikeLoopback: Loopback nicht ausnehmen. Nur für Tests.
	StrikeLoopback bool

	HandshakeTimeout time.Duration
	IdleTimeout      time.Duration
	MaxSession       time.Duration

	// Input-Drosselung pro Session in Bytes/s (Mittel) bzw. Burst-Bytes.
	InputRate  float64
	InputBurst float64

	Handler ssh.Handler
	Log     *slog.Logger
}

func DefaultConfig() Config {
	return Config{
		Addr:             ":2222",
		HostKeyPath:      "/data/host_ed25519",
		MaxConns:         500,
		MaxConnsPerIP:    5,
		HandshakeRate:    0.5,
		HandshakeBurst:   5,
		MaxAuthTries:     6,
		StrikeLimit:      5,
		StrikeWindow:     10 * time.Minute,
		BanSteps:         []time.Duration{15 * time.Minute, 6 * time.Hour, 24 * time.Hour},
		HandshakeTimeout: 10 * time.Second,
		IdleTimeout:      10 * time.Minute,
		MaxSession:       2 * time.Hour,
		InputRate:        100,
		InputBurst:       512,
	}
}

package sshserver

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/ssh"
	"go.uber.org/goleak"
	gossh "golang.org/x/crypto/ssh"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type env struct {
	addr   string
	logs   *syncBuf
	srv    *Server
	wins   chan ssh.Window
	warned chan struct{}
}

// testHandler meldet Fenstergrössen und Idle-Warnungen an den Test.
func (e *env) handler(s ssh.Session) {
	pty, winCh, _ := s.Pty()
	e.wins <- pty.Window
	go func() {
		for w := range winCh {
			select {
			case e.wins <- w:
			default:
			}
		}
	}()
	go func() {
		select {
		case <-IdleWarning(s.Context()):
			e.warned <- struct{}{}
		case <-s.Context().Done():
		}
	}()
	_, _ = io.WriteString(s, "ready\r\n")
	_, _ = io.Copy(io.Discard, s)
	// Ein Client ohne Stdin sendet sofort EOF; die Session muss trotzdem offen bleiben,
	// sonst schliesst der Server den Channel, bevor der Test seine Requests senden kann.
	<-s.Context().Done()
}

func startServer(t *testing.T, mutate func(*Config)) *env {
	t.Helper()
	e := &env{logs: &syncBuf{}, wins: make(chan ssh.Window, 64), warned: make(chan struct{}, 1)}
	cfg := DefaultConfig()
	cfg.HostKeyPath = filepath.Join(t.TempDir(), "keys", "host")
	cfg.HandshakeRate, cfg.HandshakeBurst = 1000, 1000
	cfg.Handler = e.handler
	cfg.Log = slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})) // Tests laufen über Loopback
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	e.addr, e.srv = ln.Addr().String(), srv
	return e
}

func clientCfg(auth ...gossh.AuthMethod) *gossh.ClientConfig {
	return &gossh.ClientConfig{User: "x", Auth: auth, HostKeyCallback: gossh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second}
}

func guestAuth() gossh.AuthMethod {
	return gossh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) { return nil, nil })
}

func keyAuth(t *testing.T) gossh.AuthMethod {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	sg, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return gossh.PublicKeys(sg)
}

func guest(t *testing.T, e *env) *gossh.Client {
	t.Helper()
	c, err := gossh.Dial("tcp", e.addr, clientCfg(guestAuth()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func session(t *testing.T, c *gossh.Client) *gossh.Session {
	t.Helper()
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func wantLog(t *testing.T, e *env, subs ...string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		out := e.logs.String()
		ok := true
		for _, s := range subs {
			ok = ok && strings.Contains(out, s)
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Log enthält %q nicht:\n%s", subs, out)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestExecRejected(t *testing.T) {
	e := startServer(t, nil)
	s := session(t, guest(t, e))
	if out, err := s.CombinedOutput("ls"); err == nil {
		t.Fatalf("exec wurde akzeptiert: %q", out)
	}
	wantLog(t, e, `"request_rejected"`, `"type":"exec"`)
}

func TestSubsystemRejected(t *testing.T) {
	e := startServer(t, nil)
	s := session(t, guest(t, e))
	if err := s.RequestSubsystem("sftp"); err == nil {
		t.Fatal("sftp wurde akzeptiert")
	}
	wantLog(t, e, `"type":"subsystem"`)
}

func TestEnvRejected(t *testing.T) {
	e := startServer(t, nil)
	s := session(t, guest(t, e))
	if err := s.Setenv("FOO", "bar"); err == nil {
		t.Fatal("env wurde akzeptiert")
	}
	wantLog(t, e, `"type":"env"`)
}

func TestAgentAndX11Rejected(t *testing.T) {
	e := startServer(t, nil)
	s := session(t, guest(t, e))
	for _, typ := range []string{"auth-agent-req@openssh.com", "x11-req", "signal", "foo-unknown"} {
		ok, err := s.SendRequest(typ, true, nil)
		if ok {
			t.Fatalf("%s wurde akzeptiert (err=%v)", typ, err)
		}
	}
	wantLog(t, e, `"type":"auth-agent-req@openssh.com"`, `"type":"x11-req"`)
}

func TestForwardingRejected(t *testing.T) {
	e := startServer(t, nil)
	c := guest(t, e)
	if conn, err := c.Dial("tcp", "127.0.0.1:1"); err == nil {
		_ = conn.Close()
		t.Fatal("direct-tcpip wurde akzeptiert")
	}
	if l, err := c.Listen("tcp", "127.0.0.1:0"); err == nil {
		_ = l.Close()
		t.Fatal("tcpip-forward wurde akzeptiert")
	}
	wantLog(t, e, `"channel_rejected"`, `"type":"direct-tcpip"`, `"scope":"global"`, `"type":"tcpip-forward"`)
}

func TestSecondSessionRejected(t *testing.T) {
	e := startServer(t, nil)
	c := guest(t, e)
	s1 := session(t, c)
	if err := s1.RequestPty("xterm", 24, 80, nil); err != nil {
		t.Fatal(err)
	}
	if err := s1.Shell(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NewSession(); err == nil {
		t.Fatal("zweite Session wurde akzeptiert")
	}
}

func TestNoPTYFriendlyMessage(t *testing.T) {
	e := startServer(t, nil)
	s := session(t, guest(t, e))
	out, _ := s.StdoutPipe()
	if err := s.Shell(); err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(out)
	if !strings.Contains(string(b), "ssh -t") {
		t.Fatalf("keine freundliche Meldung: %q", b)
	}
	var ee *gossh.ExitError
	if err := s.Wait(); !errors.As(err, &ee) || ee.ExitStatus() != 1 {
		t.Fatalf("erwartet Exit 1, got %v", err)
	}
}

func TestPasswordNotOffered(t *testing.T) {
	e := startServer(t, nil)
	asked := false
	_, err := gossh.Dial("tcp", e.addr, clientCfg(gossh.PasswordCallback(func() (string, error) {
		asked = true
		return "pw", nil
	})))
	if err == nil || asked {
		t.Fatalf("Passwort-Auth wird angeboten (err=%v asked=%v)", err, asked)
	}
}

func TestPublicKeyAuthSetsFingerprint(t *testing.T) {
	e := startServer(t, nil)
	c, err := gossh.Dial("tcp", e.addr, clientCfg(keyAuth(t)))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := session(t, c)
	_ = s.RequestPty("xterm", 24, 80, nil)
	if err := s.Shell(); err != nil {
		t.Fatal(err)
	}
	wantLog(t, e, `"session_start"`, `"auth":"publickey"`, `"fp":"SHA256:`)
}

func TestLegacyAlgorithmsRefused(t *testing.T) {
	e := startServer(t, nil)
	for name, mod := range map[string]func(*gossh.ClientConfig){
		"cipher": func(c *gossh.ClientConfig) { c.Ciphers = []string{"aes128-ctr"} },
		"kex":    func(c *gossh.ClientConfig) { c.KeyExchanges = []string{"diffie-hellman-group14-sha1"} },
	} {
		cfg := clientCfg(guestAuth())
		mod(cfg)
		if c, err := gossh.Dial("tcp", e.addr, cfg); err == nil {
			_ = c.Close()
			t.Fatalf("%s: Legacy-Algorithmus akzeptiert", name)
		}
	}
}

func TestWindowSizeClamped(t *testing.T) {
	e := startServer(t, nil)
	s := session(t, guest(t, e))
	if err := s.RequestPty("xterm", 65535, 65535, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Shell(); err != nil {
		t.Fatal(err)
	}
	check := func(w ssh.Window, wantW, wantH int) {
		t.Helper()
		if w.Width != wantW || w.Height != wantH {
			t.Fatalf("Fenster %dx%d, erwartet %dx%d", w.Width, w.Height, wantW, wantH)
		}
	}
	check(<-e.wins, MaxCols, MaxRows) // Pty().Window
	check(<-e.wins, MaxCols, MaxRows) // erstes Window-Event
	_ = s.WindowChange(1, 1)
	check(<-e.wins, MinCols, MinRows)
	_ = s.WindowChange(65535, 65535)
	check(<-e.wins, MaxCols, MaxRows)
}

func TestInputFloodDisconnects(t *testing.T) {
	e := startServer(t, nil)
	s := session(t, guest(t, e))
	_ = s.RequestPty("xterm", 24, 80, nil)
	in, _ := s.StdinPipe()
	if err := s.Shell(); err != nil {
		t.Fatal(err)
	}
	go func() {
		chunk := bytes.Repeat([]byte("x"), 1024)
		for range 4096 {
			if _, err := in.Write(chunk); err != nil {
				return
			}
		}
	}()
	done := make(chan struct{})
	go func() { _ = s.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Input-Flood wurde nicht getrennt")
	}
	wantLog(t, e, `"input_flood"`)
}

func TestPerIPLimit(t *testing.T) {
	e := startServer(t, func(c *Config) { c.MaxConnsPerIP = 2 })
	var conns []net.Conn
	for range 3 {
		c, err := net.Dial("tcp", e.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conns = append(conns, c)
	}
	buf := make([]byte, 8)
	for i, c := range conns {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, err := io.ReadFull(c, buf)
		if i < 2 && err != nil {
			t.Fatalf("Verbindung %d sollte ein Banner bekommen: %v", i, err)
		}
		if i == 2 && err == nil {
			t.Fatal("dritte Verbindung hätte abgewiesen werden müssen")
		}
		if i == 2 && errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("dritte Verbindung wurde nicht sofort geschlossen")
		}
	}
	wantLog(t, e, `"rate_limit"`, "too many connections from ip")
}

func TestIdleTimeoutWarnsThenDisconnects(t *testing.T) {
	e := startServer(t, func(c *Config) { c.IdleTimeout = 400 * time.Millisecond })
	s := session(t, guest(t, e))
	_ = s.RequestPty("xterm", 24, 80, nil)
	if err := s.Shell(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.warned:
	case <-time.After(3 * time.Second):
		t.Fatal("keine Idle-Warnung")
	}
	done := make(chan struct{})
	go func() { _ = s.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Idle-Session wurde nicht getrennt")
	}
	wantLog(t, e, `"idle_timeout"`)
}

func TestNoGoroutineLeakAfterDisconnect(t *testing.T) {
	opt := goleak.IgnoreCurrent()
	e := startServer(t, nil)
	c, err := gossh.Dial("tcp", e.addr, clientCfg(guestAuth()))
	if err != nil {
		t.Fatal(err)
	}
	s := session(t, c)
	_ = s.RequestPty("xterm", 24, 80, nil)
	if err := s.Shell(); err != nil {
		t.Fatal(err)
	}
	<-e.wins
	_ = s.WindowChange(100, 40)
	_ = c.Close()
	wantLog(t, e, `"session_end"`, `"disconnect"`)
	if err := e.srv.Close(); err != nil {
		t.Log(err)
	}
	goleak.VerifyNone(t, opt)
}

func TestHostKeyPersistsWithStrictPerms(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d", "host")
	a, err := LoadOrCreateHostKey(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadOrCreateHostKey(p)
	if err != nil {
		t.Fatal(err)
	}
	if gossh.FingerprintSHA256(a.PublicKey()) != gossh.FingerprintSHA256(b.PublicKey()) {
		t.Fatal("Host-Key ändert sich zwischen Starts")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("Rechte %v", st.Mode().Perm())
	}
	_ = os.Chmod(p, 0o644)
	if _, err := LoadOrCreateHostKey(p); err == nil {
		t.Fatal("offene Rechte wurden akzeptiert")
	}
}

func TestClampSize(t *testing.T) {
	for _, c := range []struct{ in, want [2]uint32 }{
		{[2]uint32{80, 24}, [2]uint32{80, 24}},
		{[2]uint32{0, 0}, [2]uint32{MinCols, MinRows}},
		{[2]uint32{19, 9}, [2]uint32{MinCols, MinRows}},
		{[2]uint32{301, 101}, [2]uint32{MaxCols, MaxRows}},
		{[2]uint32{1<<32 - 1, 1<<32 - 1}, [2]uint32{MaxCols, MaxRows}},
	} {
		if w, h := ClampSize(c.in[0], c.in[1]); w != c.want[0] || h != c.want[1] {
			t.Errorf("ClampSize(%v) = %d,%d, erwartet %v", c.in, w, h, c.want)
		}
	}
}

func TestLogInjectionSanitized(t *testing.T) {
	e := startServer(t, nil)
	s := session(t, guest(t, e))
	_, _ = s.SendRequest("evil\x1b[2J\u202e\nFAKE", true, nil)
	wantLog(t, e, `"request_rejected"`)
	if out := e.logs.String(); strings.Contains(out, `\u001b`) || strings.Contains(out, `\u202e`) || strings.Contains(out, "FAKE\"") && strings.Contains(out, `\n`) {
		t.Fatalf("Steuerzeichen im Log:\n%s", out)
	}
}

func TestPostQuantumKEX(t *testing.T) {
	e := startServer(t, nil)
	cc := clientCfg(guestAuth())
	cc.KeyExchanges = []string{gossh.KeyExchangeMLKEM768X25519}
	c, err := gossh.Dial("tcp", e.addr, cc)
	if err != nil {
		t.Fatalf("mlkem768x25519 nicht ausgehandelt: %v", err)
	}
	_ = c.Close()
}

func TestConnLevel(t *testing.T) {
	if connLevel(netip.MustParseAddr("127.0.0.1")) != slog.LevelDebug || connLevel(netip.MustParseAddr("203.0.113.9")) != slog.LevelInfo {
		t.Fatal("Loopback (Healthcheck) muss Debug sein, alles andere Info")
	}
}

func TestScannerGetsBannedAndPlayersDoNot(t *testing.T) {
	e := startServer(t, func(c *Config) {
		c.StrikeLoopback = true
		c.StrikeLimit = 3
		c.BanSteps = []time.Duration{time.Hour}
	})
	// Normale Spieler: pty, env (SendEnv), Shell, Disconnect. Das gibt nie einen Strike.
	for i := range 8 {
		cl := guest(t, e)
		s := session(t, cl)
		_ = s.Setenv("LANG", "C.UTF-8")
		if err := s.RequestPty("xterm", 24, 80, nil); err != nil {
			t.Fatalf("Spieler %d: %v", i, err)
		}
		if err := s.Shell(); err != nil {
			t.Fatalf("Spieler %d: %v", i, err)
		}
		<-e.wins
		_ = s.Close()
		_ = cl.Close()
	}
	if strings.Contains(e.logs.String(), "ip_banned") {
		t.Fatal("normale Spieler dürfen nicht gesperrt werden")
	}
	// Scanner: dreimal exec.
	for range 3 {
		cl := guest(t, e)
		_ = session(t, cl).Run("uname -a")
		_ = cl.Close()
	}
	wantLog(t, e, `"ip_banned"`, `"reason":"request:exec"`, `"level":1`)
	// Die nächste Verbindung wird sofort geschlossen, ohne SSH-Banner.
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := c.Read(make([]byte, 8)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("gesperrte IP bekam Daten (%d) oder wurde nicht sofort getrennt: %v", n, err)
	}
}

func TestFailedHandshakesBan(t *testing.T) {
	e := startServer(t, func(c *Config) {
		c.StrikeLoopback = true
		c.StrikeLimit = 3
		c.BanSteps = []time.Duration{time.Hour}
	})
	for range 3 { // TCP-Connect und gleich wieder zu, wie ein Port-Scanner
		c, err := net.Dial("tcp", e.addr)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	wantLog(t, e, `"ip_banned"`, `"reason":"handshake_failed"`)
}

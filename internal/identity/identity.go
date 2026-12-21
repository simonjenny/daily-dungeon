// Package identity: Spieler-ID = SSH-Key-Fingerprint (SHA256). Keine Passwörter.
// Gäste haben keinen Fingerprint ("") und werden nie persistiert oder gerankt.
package identity

import (
	"regexp"
	"sync"
)

// "SHA256:" + 43 Zeichen Base64 ohne Padding (so formatiert x/crypto/ssh).
var fpRe = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)

// Valid prüft das Fingerprint-Format (Defense in Depth vor jedem DB-Zugriff).
func Valid(fp string) bool { return fpRe.MatchString(fp) }

// Registry erlaubt höchstens eine aktive Session pro Fingerprint.
// Gäste (fp == "") sind unbeschränkt; sie begrenzt das Per-IP-Limit.
type Registry struct {
	mu     sync.Mutex
	active map[string]struct{}
}

func NewRegistry() *Registry { return &Registry{active: map[string]struct{}{}} }

// Acquire reserviert fp. ok=false: es läuft schon eine Session.
// release ist idempotent. Die Map ist durch MaxConns begrenzt.
func (r *Registry) Acquire(fp string) (release func(), ok bool) {
	if fp == "" {
		return func() {}, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, busy := r.active[fp]; busy {
		return nil, false
	}
	r.active[fp] = struct{}{}
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			delete(r.active, fp)
			r.mu.Unlock()
		})
	}, true
}

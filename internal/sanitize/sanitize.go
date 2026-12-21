// Package sanitize macht beliebigen Spielertext terminal-sicher.
//
// Allowlist statt Blocklist: erlaubt sind Buchstaben, Ziffern, Satzzeichen,
// Symbole, Zeichen-Kombinationen (Marks, begrenzt) und das ASCII-Leerzeichen.
// Alles andere (C0/C1, DEL, Format-Zeichen wie Bidi und Zero-Width, Private
// Use, Surrogate, Nicht-Zeichen, andere Leerzeichen, ungültiges UTF-8)
// wird entfernt. Ergebnis ist NFC und hat eine begrenzte Anzeigebreite.
//
// Aufruf: vor dem Speichern UND vor dem Rendern/Loggen.
package sanitize

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"golang.org/x/text/unicode/norm"
)

const (
	// maxInputBytes begrenzt die Arbeit pro Aufruf (Angreifer-kontrollierte Länge).
	maxInputBytes = 4096
	// maxMarks begrenzt kombinierende Zeichen pro Grapheme (Zalgo-Schutz).
	maxMarks = 2

	NameMin    = 3
	NameMax    = 16
	MessageMax = 60
	LogMax     = 120
)

// ErrName: Name nach der Bereinigung zu kurz oder ohne Buchstabe/Ziffer.
var ErrName = errors.New("ungültiger Name")

func allowed(r rune) bool {
	switch {
	case r == ' ':
		return true
	case r == utf8.RuneError, r == 0xFFFE, r == 0xFFFF:
		return false
	case unicode.IsLetter(r), unicode.IsNumber(r), unicode.IsPunct(r), unicode.IsSymbol(r), unicode.IsMark(r):
		return true
	}
	return false // Cc, Cf, Co, Cs, Z* (ausser ' '), unbekannt
}

// Text bereinigt s und kürzt es auf höchstens maxWidth Terminalspalten.
func Text(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if len(s) > maxInputBytes {
		s = s[:maxInputBytes]
	}
	s = norm.NFC.String(strings.ToValidUTF8(s, ""))

	var out strings.Builder
	width, lastSpace := 0, true // führende Leerzeichen unterdrücken
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		cluster, ok := clean(g.Str())
		if !ok {
			continue
		}
		if cluster == " " {
			if lastSpace {
				continue
			}
			lastSpace = true
		} else {
			lastSpace = false
		}
		w := uniseg.StringWidth(cluster)
		if width+w > maxWidth {
			break
		}
		width += w
		out.WriteString(cluster)
	}
	return strings.TrimRight(out.String(), " ")
}

// clean filtert ein Grapheme-Cluster. ok=false: ganz verwerfen.
func clean(cluster string) (string, bool) {
	var b strings.Builder
	marks, base, spaceBase := 0, false, false
	for _, r := range cluster {
		if !allowed(r) {
			continue
		}
		if unicode.IsMark(r) {
			if !base || spaceBase || marks >= maxMarks {
				continue // Mark ohne Basis, auf Leerzeichen oder zu viele
			}
			marks++
		} else if !base {
			base, spaceBase = true, r == ' '
		}
		b.WriteRune(r)
	}
	return b.String(), base
}

// Name prüft und bereinigt einen Spielernamen (3–16 Zeichen).
func Name(s string) (string, error) {
	n := Text(s, NameMax)
	if uniseg.GraphemeClusterCount(n) < NameMin || !strings.ContainsFunc(n, func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r)
	}) {
		return "", ErrName
	}
	return n, nil
}

// Message bereinigt einen Grabstein-Text (höchstens 60 Spalten).
func Message(s string) string { return Text(s, MessageMax) }

// Log bereinigt beliebigen Text für Logzeilen.
func Log(s string) string { return Text(s, LogMax) }

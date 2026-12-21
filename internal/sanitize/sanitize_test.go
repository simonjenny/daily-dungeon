package sanitize

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"golang.org/x/text/unicode/norm"
)

func TestText(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain", "Hallo Welt", "Hallo Welt"},
		{"umlaute", "Grüezi Zürich", "Grüezi Zürich"},
		{"ansi csi", "\x1b[31mrot\x1b[0m", "[31mrot[0m"}, // ESC weg, Rest ist harmloser Text
		{"osc title", "a\x1b]0;pwn\x07b", "a]0;pwnb"},
		{"c0 und del", "a\x00b\x07c\x7fd\r\ne\tf", "abcdef"},
		{"c1 csi", "a\u009b31mb", "a31mb"},
		{"bidi", "abc\u202edef\u2066x", "abcdefx"},
		{"zero width", "a\u200bb\u200dc\ufeffd", "abcd"},
		{"zeilentrenner", "a\u2028b\u2029c", "abc"},
		{"nbsp und ideographic space", "a\u00a0b\u3000c", "abc"},
		{"spaces kollabieren", "  a   b  ", "a b"},
		{"private use", "a\ue000b", "ab"},
		{"nicht-zeichen", "a\ufffeb\uffffc", "abc"},
		{"ungueltig utf8", "a\xff\xfeb", "ab"},
		{"surrogat", "a\xed\xa0\x80b", "ab"},
		{"tag chars", "a\U000E0041b", "ab"},
		{"nfc", "e\u0301", "\u00e9"},
		{"zalgo", "a\u0301\u0302\u0303\u0304\u0305b", "\u00e1\u0302\u0303b"}, // NFC: á, dann max. 2 weitere Marks
		{"mark ohne basis", "\u0301abc", "abc"},
		{"emoji", "Held 🧙", "Held 🧙"},
		{"nur steuerzeichen", "\x1b\x07\u200b", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Text(c.in, 100); got != norm.NFC.String(c.want) {
				t.Errorf("Text(%q) = %q, erwartet %q", c.in, got, c.want)
			}
		})
	}
}

func TestTextWidth(t *testing.T) {
	if got := Text("abcdefghij", 5); got != "abcde" {
		t.Errorf("got %q", got)
	}
	// CJK-Zeichen sind 2 Spalten breit: 3 passen in 7 Spalten, das vierte nicht.
	if got := Text("日本語字", 7); got != "日本語" {
		t.Errorf("got %q", got)
	}
	if got := Text("🧙🧙🧙", 5); uniseg.StringWidth(got) > 5 {
		t.Errorf("zu breit: %q", got)
	}
	if got := Text("abc", 0); got != "" {
		t.Errorf("got %q", got)
	}
	if got := Text(strings.Repeat("a", 1<<20), 10); got != "aaaaaaaaaa" {
		t.Errorf("got %q", got)
	}
}

func TestName(t *testing.T) {
	for _, in := range []string{"", "ab", "\x1b\x1b\x1b", "   ", "!!!", "a\u200bb", "\u202e\u202e\u202e"} {
		if n, err := Name(in); err == nil {
			t.Errorf("Name(%q) = %q, sollte scheitern", in, n)
		}
	}
	for in, want := range map[string]string{
		"Simon":                      "Simon",
		"  Sim\x1b[31mon  ":          "Sim[31mon",
		"ÄÖÜ":                        "ÄÖÜ",
		"abcdefghijklmnopqrstuvwxyz": "abcdefghijklmnop",
	} {
		if got, err := Name(in); err != nil || got != want {
			t.Errorf("Name(%q) = %q, %v; erwartet %q", in, got, err, want)
		}
	}
}

func TestMessageAndLog(t *testing.T) {
	if got := Message(strings.Repeat("x", 200)); len(got) != MessageMax {
		t.Errorf("Message-Länge %d", len(got))
	}
	if strings.ContainsAny(Log("a\nb\x1b[2Jc"), "\n\x1b") {
		t.Error("Log enthält Steuerzeichen")
	}
}

func checkInvariants(t *testing.T, in string, w int) {
	t.Helper()
	out := Text(in, w)
	if !utf8.ValidString(out) {
		t.Fatalf("ungültiges UTF-8: %q -> %q", in, out)
	}
	if !norm.NFC.IsNormalString(out) {
		t.Fatalf("nicht NFC: %q -> %q", in, out)
	}
	if uniseg.StringWidth(out) > w {
		t.Fatalf("zu breit: %q -> %q", in, out)
	}
	if out != strings.TrimSpace(out) || strings.Contains(out, "  ") {
		t.Fatalf("Leerzeichen: %q -> %q", in, out)
	}
	for _, r := range out {
		if r != ' ' && !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsPunct(r) && !unicode.IsSymbol(r) && !unicode.IsMark(r) {
			t.Fatalf("verbotenes Zeichen %U: %q -> %q", r, in, out)
		}
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) || r == utf8.RuneError {
			t.Fatalf("verbotene Kategorie %U: %q -> %q", r, in, out)
		}
	}
}

func FuzzText(f *testing.F) {
	for _, s := range []string{"", "abc", "\x1b[31m", "a\u202eb", "e\u0301\u0301\u0301\u0301", "🧙\u200d♂\ufe0f", "\xff\xfe", "日本語", "\u0301"} {
		f.Add(s, 16)
	}
	f.Fuzz(func(t *testing.T, s string, w int) {
		w = w%301 + 1
		if w < 1 {
			w = 1
		}
		checkInvariants(t, s, w)
	})
}

func FuzzName(f *testing.F) {
	f.Add("Simon")
	f.Add("\x1b[2J\x1b[H")
	f.Fuzz(func(t *testing.T, s string) {
		n, err := Name(s)
		if err != nil {
			return
		}
		checkInvariants(t, n, NameMax)
		if uniseg.GraphemeClusterCount(n) < NameMin {
			t.Fatalf("zu kurz: %q", n)
		}
	})
}

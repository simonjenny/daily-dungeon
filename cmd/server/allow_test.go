package main

import (
	"testing"
	"time"
)

func TestParseAllowIPsAndBanSteps(t *testing.T) {
	p, err := parsePrefixes(" 203.0.113.7, 2001:db8::/48 ,")
	if err != nil || len(p) != 2 || p[0].String() != "203.0.113.7/32" || p[1].String() != "2001:db8::/48" {
		t.Fatalf("parsePrefixes: %v %v", p, err)
	}
	if p, err := parsePrefixes(""); err != nil || len(p) != 0 {
		t.Fatalf("leer muss erlaubt sein: %v %v", p, err)
	}
	if _, err := parsePrefixes("nope"); err == nil {
		t.Fatal("ungültige IP muss ein Startfehler sein")
	}
	d, err := parseDurations("15m, 6h,24h")
	if err != nil || len(d) != 3 || d[1] != 6*time.Hour {
		t.Fatalf("parseDurations: %v %v", d, err)
	}
	if _, err := parseDurations("15m,-1h"); err == nil {
		t.Fatal("negative Dauer muss abgelehnt werden")
	}
}

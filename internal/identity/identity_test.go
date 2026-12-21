package identity

import (
	"strings"
	"sync"
	"testing"
)

var fp1 = "SHA256:" + strings.Repeat("A", 43)
var fp2 = "SHA256:" + strings.Repeat("B", 43)

func TestValid(t *testing.T) {
	for _, ok := range []string{fp1, fp2, "SHA256:" + strings.Repeat("a+/", 14) + "a"} {
		if !Valid(ok) {
			t.Errorf("%q sollte gültig sein", ok)
		}
	}
	for _, bad := range []string{
		"", "SHA256:", "SHA256:" + strings.Repeat("A", 42), "SHA256:" + strings.Repeat("A", 44),
		"MD5:" + strings.Repeat("A", 43), fp1 + "\n", "'; DROP TABLE players;--",
		"SHA256:" + strings.Repeat("A", 42) + "=", " " + fp1,
	} {
		if Valid(bad) {
			t.Errorf("%q sollte ungültig sein", bad)
		}
	}
}

func TestRegistryOneSessionPerFingerprint(t *testing.T) {
	r := NewRegistry()
	rel, ok := r.Acquire(fp1)
	if !ok {
		t.Fatal("erste Session muss klappen")
	}
	if _, ok := r.Acquire(fp1); ok {
		t.Fatal("zweite Session mit gleichem Key muss scheitern")
	}
	if _, ok := r.Acquire(fp2); !ok {
		t.Fatal("anderer Key muss klappen")
	}
	rel()
	rel() // idempotent
	if _, ok := r.Acquire(fp1); !ok {
		t.Fatal("nach release muss es wieder klappen")
	}
}

func TestGuestsUnlimited(t *testing.T) {
	r := NewRegistry()
	for range 3 {
		if _, ok := r.Acquire(""); !ok {
			t.Fatal("Gäste sind nicht beschränkt")
		}
	}
	if len(r.active) != 0 {
		t.Fatal("Gäste dürfen nicht registriert werden")
	}
}

func TestRegistryConcurrent(t *testing.T) {
	r := NewRegistry()
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := r.Acquire(fp1); ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d Gewinner statt 1", wins)
	}
}

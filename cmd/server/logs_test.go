package main

import (
	"os"
	"testing"
)

func TestDropClientEOF(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "log")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := dropClientEOF{f}
	_, _ = d.Write([]byte(`{"level":"error","msg":"app exit with error","error":"bubbletea: error writing to screen: EOF"}` + "\n"))
	_, _ = d.Write([]byte(`{"level":"error","msg":"app exit with error","error":"bubbletea: error flushing update to the writer: EOF"}` + "\n"))
	_, _ = d.Write([]byte(`{"level":"error","msg":"panic in window change handler"}` + "\n"))
	b, _ := os.ReadFile(f.Name())
	if string(b) != `{"level":"error","msg":"panic in window change handler"}`+"\n" {
		t.Fatalf("falsch gefiltert: %q", b)
	}
}

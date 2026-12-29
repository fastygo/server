package main

import (
	"testing"

	"github.com/fastygo/server/pkg/store/memory"
)

func TestNewWorker(t *testing.T) {
	st := memory.NewStore()
	if w, err := newWorker(st, "", "", ""); w != nil || err != nil {
		t.Fatal("disabled worker")
	}
	if _, err := newWorker(st, "http://x", " , ", ""); err == nil {
		t.Fatal("missing topics accepted")
	}
	if _, err := newWorker(nil, "http://x", "a", ""); err == nil {
		t.Fatal("nil queue accepted")
	}
	if w, err := newWorker(st, "http://x", "a,b", "s"); err != nil || w == nil {
		t.Fatal(err)
	}
}

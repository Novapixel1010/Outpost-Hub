package main

import (
	"bytes"
	"os"
	"testing"
)

// The committed badge must be what this generator makes, so it can be
// reviewed and changed here.
func TestCommittedBadgeIsUpToDate(t *testing.T) {
	got, err := os.ReadFile("../../web/rive/outpost.riv")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, Build()) {
		t.Fatal("web/rive/outpost.riv is stale: run go run ./tools/rivgen > web/rive/outpost.riv")
	}
}

func TestHeader(t *testing.T) {
	b := Build()
	if !bytes.HasPrefix(b, []byte("RIVE\x07\x00\x00")) {
		t.Fatalf("header % x", b[:8])
	}
}

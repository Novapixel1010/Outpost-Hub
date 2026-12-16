package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The committed animations must be what this generator makes, so they
// can be reviewed and changed here.
func TestCommittedFilesAreUpToDate(t *testing.T) {
	for name, want := range Files() {
		got, err := os.ReadFile(filepath.Join("../../web/rive", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("web/rive/%s is stale: run go run ./tools/rivgen web/rive", name)
		}
		if !bytes.HasPrefix(want, []byte("RIVE\x07\x00\x00")) {
			t.Errorf("%s header % x", name, want[:8])
		}
	}
}

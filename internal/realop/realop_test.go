package realop

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindWithExplicitEnv(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "op")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake: %v", err)
	}
	t.Setenv("OP_REAL_BIN", fake)

	got, err := Find()
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	if got != fake {
		t.Fatalf("Find() = %q, want %q", got, fake)
	}
}

func TestFindSkipsNonExecutable(t *testing.T) {
	dir := t.TempDir()
	nonExec := filepath.Join(dir, "op")
	if err := os.WriteFile(nonExec, []byte("plain"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	t.Setenv("OP_REAL_BIN", nonExec)

	if _, err := Find(); err == nil {
		t.Fatal("expected error for non-executable OP_REAL_BIN")
	}
}

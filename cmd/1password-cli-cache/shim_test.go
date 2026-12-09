package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureAndRemoveShellPath(t *testing.T) {
	dir := t.TempDir()
	rc := filepath.Join(dir, ".zshrc")

	// 1. Existing user content without .local/bin
	orig := "export EDITOR=vim\n"
	if err := os.WriteFile(rc, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	added, err := ensureShellPath(rc)
	if err != nil || !added {
		t.Fatalf("first ensureShellPath = (%v, %v), want (true, nil)", added, err)
	}
	// 2. Idempotent second call
	added2, err := ensureShellPath(rc)
	if err != nil || added2 {
		t.Fatalf("second ensureShellPath = (%v, %v), want (false, nil)", added2, err)
	}

	gotBytes, _ := os.ReadFile(rc)
	got := string(gotBytes)
	if !strings.Contains(got, shimShellMarker) || !strings.Contains(got, shimShellPathLine) {
		t.Fatalf("expected marker & PATH line in %q", got)
	}

	// 3. Clean removal restores original content
	removed, err := removeShellPath(rc)
	if err != nil || !removed {
		t.Fatalf("removeShellPath = (%v, %v), want (true, nil)", removed, err)
	}
	afterBytes, _ := os.ReadFile(rc)
	if string(afterBytes) != orig {
		t.Fatalf("after removal got %q, want %q", string(afterBytes), orig)
	}

	// 4. Never touches hand-written user PATH containing .local/bin
	manual := "export PATH=\"$HOME/.local/bin:$PATH\"\n"
	if err := os.WriteFile(rc, []byte(manual), 0o644); err != nil {
		t.Fatal(err)
	}
	added3, err := ensureShellPath(rc)
	if err != nil || added3 {
		t.Fatalf("ensureShellPath on manual PATH = (%v, %v), want (false, nil)", added3, err)
	}
	removed2, err := removeShellPath(rc)
	if err != nil || removed2 {
		t.Fatalf("removeShellPath on manual PATH = (%v, %v), want (false, nil)", removed2, err)
	}
	manualAfter, _ := os.ReadFile(rc)
	if string(manualAfter) != manual {
		t.Fatalf("manual PATH altered: %q", string(manualAfter))
	}
}

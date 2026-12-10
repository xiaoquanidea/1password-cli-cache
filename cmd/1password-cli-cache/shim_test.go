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

	// 1. Existing user content without shim block
	orig := "export EDITOR=vim\n"
	if err := os.WriteFile(rc, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	added, err := ensureShellPath(rc)
	if err != nil || !added {
		t.Fatalf("first ensureShellPath = (%v, %v), want (true, nil)", added, err)
	}
	// 2. Idempotent second call when already at end of file
	added2, err := ensureShellPath(rc)
	if err != nil || added2 {
		t.Fatalf("second ensureShellPath = (%v, %v), want (false, nil)", added2, err)
	}

	gotBytes, _ := os.ReadFile(rc)
	got := string(gotBytes)
	if !strings.Contains(got, shimShellMarker) || !strings.Contains(got, shimZshPathLine) {
		t.Fatalf("expected marker & dedup zsh shim PATH line in %q", got)
	}

	// 3. Clean removal restores original content byte-for-byte
	removed, err := removeShellPath(rc)
	if err != nil || !removed {
		t.Fatalf("removeShellPath = (%v, %v), want (true, nil)", removed, err)
	}
	afterBytes, _ := os.ReadFile(rc)
	if string(afterBytes) != orig {
		t.Fatalf("after removal got %q, want %q", string(afterBytes), orig)
	}

	// 4. Appends dedicated shim PATH EVEN when user already has manual ~/.local/bin + brew shellenv,
	// and never touches the user's hand-written lines on removal.
	manual := "export PATH=\"$HOME/.local/bin:$PATH\"\neval \"$(/opt/homebrew/bin/brew shellenv)\"\n"
	if err := os.WriteFile(rc, []byte(manual), 0o644); err != nil {
		t.Fatal(err)
	}
	added3, err := ensureShellPath(rc)
	if err != nil || !added3 {
		t.Fatalf("ensureShellPath on manual PATH = (%v, %v), want (true, nil)", added3, err)
	}
	afterManualAdd, _ := os.ReadFile(rc)
	if !strings.HasSuffix(string(afterManualAdd), shimShellMarker+"\n"+shimZshPathLine+"\n") {
		t.Fatalf("dedicated shim block must be at END of rc file:\n%s", string(afterManualAdd))
	}
	removed2, err := removeShellPath(rc)
	if err != nil || !removed2 {
		t.Fatalf("removeShellPath = (%v, %v), want (true, nil)", removed2, err)
	}
	manualAfter, _ := os.ReadFile(rc)
	if string(manualAfter) != manual {
		t.Fatalf("manual PATH altered after remove:\nGOT:\n%q\nWANT:\n%q", string(manualAfter), manual)
	}

	// 5. Migrates legacy v0.9.6 (~/.local/bin) and v0.9.7 (non-dedup export) blocks to dedup line at END.
	legacy := shimShellMarker + "\n" + legacyShimShellPathLn + "\n\neval \"$(/opt/homebrew/bin/brew shellenv)\"\n"
	if err := os.WriteFile(rc, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	migrated, err := ensureShellPath(rc)
	if err != nil || !migrated {
		t.Fatalf("ensureShellPath legacy migration = (%v, %v), want (true, nil)", migrated, err)
	}
	afterMigBytes, _ := os.ReadFile(rc)
	afterMig := string(afterMigBytes)
	if strings.Contains(afterMig, legacyShimShellPathLn) {
		t.Fatalf("legacy ~/.local/bin line should have been migrated away:\n%s", afterMig)
	}
	if !strings.HasSuffix(afterMig, shimShellMarker+"\n"+shimZshPathLine+"\n") {
		t.Fatalf("migrated block should be at END of file:\n%s", afterMig)
	}
	if _, err := removeShellPath(rc); err != nil {
		t.Fatal(err)
	}
	cleanAfterMig, _ := os.ReadFile(rc)
	if strings.TrimSpace(string(cleanAfterMig)) != `eval "$(/opt/homebrew/bin/brew shellenv)"` {
		t.Fatalf("unexpected content after removing migrated block: %q", string(cleanAfterMig))
	}

	// 6. Bash rc file uses bash-compatible dedup line and removes cleanly.
	brc := filepath.Join(dir, ".bashrc")
	if err := os.WriteFile(brc, []byte(shimShellMarker+"\n"+legacyDedicatedPathLn+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := ensureShellPath(brc); err != nil || !changed {
		t.Fatalf("bash ensureShellPath = (%v, %v), want (true, nil)", changed, err)
	}
	bGot, _ := os.ReadFile(brc)
	if !strings.Contains(string(bGot), shimBashPathLine) || strings.Contains(string(bGot), legacyDedicatedPathLn) {
		t.Fatalf("expected migrated bash dedup line, got %q", string(bGot))
	}
	if removed, err := removeShellPath(brc); err != nil || !removed {
		t.Fatalf("bash removeShellPath = (%v, %v), want (true, nil)", removed, err)
	}
	bAfter, _ := os.ReadFile(brc)
	if strings.TrimSpace(string(bAfter)) != "" {
		t.Fatalf("expected empty bashrc after removal, got %q", string(bAfter))
	}
}

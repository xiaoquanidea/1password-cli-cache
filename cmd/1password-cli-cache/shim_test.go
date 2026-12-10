package main

import (
	"os"
	"os/exec"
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
	// 2. Idempotent second call
	added2, err := ensureShellPath(rc)
	if err != nil || added2 {
		t.Fatalf("second ensureShellPath = (%v, %v), want (false, nil)", added2, err)
	}

	gotBytes, _ := os.ReadFile(rc)
	got := string(gotBytes)
	if !strings.Contains(got, shimShellMarker) || !strings.Contains(got, shimZshHookLine) {
		t.Fatalf("expected marker & env.zsh hook in %q", got)
	}

	// 3. Clean removal restores original content byte-for-byte
	removed, deletedFile, err := removeShellPath(rc)
	if err != nil || !removed || deletedFile {
		t.Fatalf("removeShellPath = (%v, %v, %v), want (true, false, nil)", removed, deletedFile, err)
	}
	afterBytes, _ := os.ReadFile(rc)
	if string(afterBytes) != orig {
		t.Fatalf("after removal got %q, want %q", string(afterBytes), orig)
	}

	// 4. Appends hook AFTER manual ~/.local/bin + brew shellenv, and never alters manual lines on removal.
	manual := "export PATH=\"$HOME/.local/bin:$PATH\"\neval \"$(/opt/homebrew/bin/brew shellenv)\"\n"
	if err := os.WriteFile(rc, []byte(manual), 0o644); err != nil {
		t.Fatal(err)
	}
	if added3, err := ensureShellPath(rc); err != nil || !added3 {
		t.Fatalf("ensureShellPath on manual PATH = (%v, %v), want (true, nil)", added3, err)
	}
	afterManualAdd, _ := os.ReadFile(rc)
	if !strings.HasSuffix(string(afterManualAdd), shimShellMarker+"\n"+shimZshHookLine+"\n") {
		t.Fatalf("hook block must be at END of rc file:\n%s", string(afterManualAdd))
	}
	if removed2, _, err := removeShellPath(rc); err != nil || !removed2 {
		t.Fatalf("removeShellPath = (%v, %v), want (true, nil)", removed2, err)
	}
	manualAfter, _ := os.ReadFile(rc)
	if string(manualAfter) != manual {
		t.Fatalf("manual PATH altered after remove:\nGOT:\n%q\nWANT:\n%q", string(manualAfter), manual)
	}

	// 5. Migrates all legacy v0.9.6 / v0.9.7 / v0.9.8 lines to fixed env hook.
	for _, legacyLine := range []string{legacyShimShellPathLn, legacyDedicatedPathLn, legacyZshDedupLine} {
		legacy := shimShellMarker + "\n" + legacyLine + "\n\neval \"$(/opt/homebrew/bin/brew shellenv)\"\n"
		if err := os.WriteFile(rc, []byte(legacy), 0o644); err != nil {
			t.Fatal(err)
		}
		if migrated, err := ensureShellPath(rc); err != nil || !migrated {
			t.Fatalf("ensureShellPath legacy(%q) = (%v, %v), want (true, nil)", legacyLine, migrated, err)
		}
		afterMigBytes, _ := os.ReadFile(rc)
		afterMig := string(afterMigBytes)
		if strings.Contains(afterMig, legacyLine) {
			t.Fatalf("legacy line %q was not migrated:\n%s", legacyLine, afterMig)
		}
		if !strings.HasSuffix(afterMig, shimShellMarker+"\n"+shimZshHookLine+"\n") {
			t.Fatalf("migrated hook should be at END:\n%s", afterMig)
		}
		if _, _, err := removeShellPath(rc); err != nil {
			t.Fatal(err)
		}
		cleanAfterMig, _ := os.ReadFile(rc)
		if strings.TrimSpace(string(cleanAfterMig)) != `eval "$(/opt/homebrew/bin/brew shellenv)"` {
			t.Fatalf("unexpected content after removing migrated block: %q", string(cleanAfterMig))
		}
	}

	// 6. Preserves user hook placement when later lines do NOT mutate PATH.
	placed := shimShellMarker + "\n" + shimZshHookLine + "\n\nalias ll='ls -la'\n"
	if err := os.WriteFile(rc, []byte(placed), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := ensureShellPath(rc); err != nil || changed {
		t.Fatalf("ensureShellPath moved safe hook unnecessarily: (%v, %v)", changed, err)
	}

	// 7. Removes an empty rc file completely if it only contained our block (zero residue).
	onlyOurs := filepath.Join(dir, ".zprofile")
	if added, err := ensureShellPath(onlyOurs); err != nil || !added {
		t.Fatalf("ensureShellPath new file = (%v, %v), want (true, nil)", added, err)
	}
	removed, deletedFile, err = removeShellPath(onlyOurs)
	if err != nil || !removed || !deletedFile {
		t.Fatalf("removeShellPath empty-only = (%v, %v, %v), want (true, true, nil)", removed, deletedFile, err)
	}
	if _, serr := os.Lstat(onlyOurs); !os.IsNotExist(serr) {
		t.Fatalf("expected %s to be deleted when empty after stripping our block", onlyOurs)
	}

	// 8. Refuses to overwrite symlinked dotfiles (e.g. stow / nix home-manager).
	realTarget := filepath.Join(dir, "managed-zshrc")
	if err := os.WriteFile(realTarget, []byte("export EDITOR=nvim\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symRC := filepath.Join(dir, ".zshrc-link")
	if err := os.Symlink(realTarget, symRC); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureShellPath(symRC); err == nil {
		t.Fatalf("expected ensureShellPath to refuse modifying symlinked dotfile")
	}
	// And removeShellPath does not touch symlink either.
	if rem, del, err := removeShellPath(symRC); err != nil || rem || del {
		t.Fatalf("removeShellPath on symlink = (%v, %v, %v), want (false, false, nil)", rem, del, err)
	}
}

func TestShellRCSelectionAndStrayCleanup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")

	// Simulate user who has ~/.profile (e.g. from rustup) AND a stray ~/.bash_profile
	// previously created by v0.9.7 containing ONLY our old block.
	profile := filepath.Join(home, ".profile")
	if err := os.WriteFile(profile, []byte(". \"$HOME/.cargo/env\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	strayBashProfile := filepath.Join(home, ".bash_profile")
	if err := os.WriteFile(strayBashProfile, []byte(shimShellMarker+"\n"+legacyDedicatedPathLn+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	strayZshrc := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(strayZshrc, []byte(shimShellMarker+"\n"+legacyZshDedupLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cleanupStrayCreatedRCFiles(home)

	if _, err := os.Lstat(strayBashProfile); !os.IsNotExist(err) {
		t.Fatalf("expected stray ~/.bash_profile to be removed")
	}
	if _, err := os.Lstat(strayZshrc); !os.IsNotExist(err) {
		t.Fatalf("expected stray empty-except-us ~/.zshrc to be removed")
	}

	targets := shellRCPathsForInstall(home)
	joined := strings.Join(targets, ",")
	if !strings.Contains(joined, filepath.Join(home, ".zshenv")) ||
		!strings.Contains(joined, filepath.Join(home, ".zprofile")) ||
		!strings.Contains(joined, profile) {
		t.Fatalf("expected .zshenv, .zprofile, and .profile in targets, got %v", targets)
	}
	if strings.Contains(joined, ".zshrc") {
		t.Fatalf("must NOT create absent .zshrc, got %v", targets)
	}
	if strings.Contains(joined, ".bash_profile") {
		t.Fatalf("must NOT shadow existing .profile with .bash_profile, got %v", targets)
	}
	if shimPathLineForRC(profile) != shimShHookLine {
		t.Fatalf("expected POSIX env.sh hook for .profile, got %q", shimPathLineForRC(profile))
	}

	// Simulate upgrade from v0.9.7/v0.9.8 where old uninstall left 0-byte empty .bash_profile & .zshrc.
	if err := os.WriteFile(strayBashProfile, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(strayZshrc, []byte(" \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cleanupStrayCreatedRCFiles(home)
	if _, err := os.Lstat(strayBashProfile); !os.IsNotExist(err) {
		t.Fatalf("expected 0-byte leftover ~/.bash_profile from legacy upgrade to be removed")
	}
	if _, err := os.Lstat(strayZshrc); !os.IsNotExist(err) {
		t.Fatalf("expected whitespace-only leftover ~/.zshrc from legacy upgrade to be removed")
	}
}

func TestCustomZDotDirFromZshenv(t *testing.T) {
	home := t.TempDir()
	customZ := filepath.Join(home, ".config", "zsh")
	if err := os.MkdirAll(customZ, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "") // Simulate macOS GUI App where shell env ZDOTDIR is not inherited

	if err := os.WriteFile(filepath.Join(home, ".zshenv"), []byte("export ZDOTDIR=\"$HOME/.config/zsh\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customZ, ".zshrc"), []byte("# custom zshrc\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	installTargets := strings.Join(shellRCPathsForInstall(home), ",")
	for _, want := range []string{
		filepath.Join(home, ".zshenv"),
		filepath.Join(customZ, ".zprofile"),
		filepath.Join(customZ, ".zshrc"),
	} {
		if !strings.Contains(installTargets, want) {
			t.Fatalf("expected %s in install targets, got %s", want, installTargets)
		}
	}

	uninstallTargets := strings.Join(shellRCPathsForUninstall(home), ",")
	for _, want := range []string{
		filepath.Join(home, ".zshenv"),
		filepath.Join(customZ, ".zprofile"),
		filepath.Join(customZ, ".zshrc"),
	} {
		if !strings.Contains(uninstallTargets, want) {
			t.Fatalf("expected %s in uninstall targets, got %s", want, uninstallTargets)
		}
	}
}

func TestManagedEnvScriptsLiveShells(t *testing.T) {
	home := t.TempDir()
	binDir := dedicatedShimDir(home)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installManagedEnvFiles(home); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat("/bin/zsh"); err == nil {
		zshCases := []struct {
			name     string
			preamble string
			initPath string
			want     string
		}{
			{
				name:     "dedup_and_prepend",
				initPath: "/opt/homebrew/bin:" + binDir + ":/usr/bin:" + binDir + ":/a b",
				want:     binDir + ":/opt/homebrew/bin:/usr/bin:/a b",
			},
			{
				name:     "hostile_setopts",
				preamble: "set -eu; setopt KSH_ARRAYS SH_WORD_SPLIT GLOB_SUBST POSIX_BUILTINS;",
				initPath: "/opt/homebrew/bin:/tmp/[foo*:/a b:" + binDir + ":" + binDir + ":/usr/bin",
				want:     binDir + ":/opt/homebrew/bin:/tmp/[foo*:/a b:/usr/bin",
			},
			{
				name:     "empty_path",
				preamble: "set -eu; setopt KSH_ARRAYS;",
				initPath: "",
				want:     binDir,
			},
		}
		for _, tc := range zshCases {
			t.Run("zsh/"+tc.name, func(t *testing.T) {
				script := tc.preamble + ` PATH="` + tc.initPath + `"; ` + shimZshHookLine + `; printf "%s" "$PATH"`
				cmd := exec.Command("/bin/zsh", "-f", "-c", script)
				cmd.Env = []string{"HOME=" + home}
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("zsh failed: %v\noutput: %s", err, string(out))
				}
				if string(out) != tc.want {
					t.Fatalf("got PATH=%q, want %q", string(out), tc.want)
				}
			})
		}
	}

	for _, shBin := range []string{"/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(shBin); err != nil {
			continue
		}
		shCases := []struct {
			name     string
			initPath string
			unset    bool
			want     string
		}{
			{
				name:     "adjacent_dups_and_spaces",
				initPath: "/opt/homebrew/bin:" + binDir + ":" + binDir + ":/a b:/usr/bin:" + binDir,
				want:     binDir + ":/opt/homebrew/bin:/a b:/usr/bin",
			},
			{
				name:     "empty_path_no_trailing_colon",
				initPath: "",
				want:     binDir,
			},
			{
				name:  "unset_path",
				unset: true,
				want:  binDir,
			},
		}
		for _, tc := range shCases {
			t.Run(filepath.Base(shBin)+"/"+tc.name, func(t *testing.T) {
				var script string
				env := []string{"HOME=" + home}
				if tc.unset {
					script = `unset PATH; set -eu; ` + shimShHookLine + `; printf "%s" "$PATH"`
				} else {
					env = append(env, "PATH="+tc.initPath)
					script = `set -eu; ` + shimShHookLine + `; printf "%s" "$PATH"`
				}
				cmd := exec.Command(shBin, "-c", script)
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s failed: %v\noutput: %s", shBin, err, string(out))
				}
				if string(out) != tc.want {
					t.Fatalf("got PATH=%q, want %q", string(out), tc.want)
				}
			})
		}
	}

	// Verify missing env.zsh leaves exit status 0 (no red prompt error after uninstall).
	removeManagedEnvFilesAndEmptyDirs(home)
	if _, err := os.Stat("/bin/zsh"); err == nil {
		cmd := exec.Command("/bin/zsh", "-f", "-c", shimZshHookLine)
		cmd.Env = []string{"HOME=" + home}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("missing env.zsh hook returned non-zero: %v (%s)", err, string(out))
		}
	}
}

package realop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Find locates the official 1Password CLI binary while never resolving back
// to our own wrapper executable (preventing infinite recursion).
func Find() (string, error) {
	selfPath, _ := os.Executable()
	selfReal := evalPath(selfPath)

	if explicit := strings.TrimSpace(os.Getenv("OP_REAL_BIN")); explicit != "" {
		if !isExecutableFile(explicit) {
			return "", errors.New("OP_REAL_BIN does not point to an executable file: " + explicit)
		}
		if isSelfOrCacheWrapper(explicit, selfReal) {
			return "", errors.New("OP_REAL_BIN points to 1password-cli-cache itself (would recurse): " + explicit)
		}
		return explicit, nil
	}

	pathEnv := os.Getenv("PATH")
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, "op")
		if !isExecutableFile(candidate) {
			continue
		}
		if isSelfOrCacheWrapper(candidate, selfReal) {
			continue
		}
		return candidate, nil
	}

	for _, fallback := range []string{"/opt/homebrew/bin/op", "/usr/local/bin/op"} {
		if isExecutableFile(fallback) && !isSelfOrCacheWrapper(fallback, selfReal) {
			return fallback, nil
		}
	}

	return "", errors.New("could not find real 1Password CLI binary 'op' in PATH or standard locations")
}

// ResolvedPath returns the symlink-resolved path of bin (e.g. including Homebrew Caskroom version).
func ResolvedPath(bin string) string {
	return evalPath(bin)
}

// IsCacheWrapper reports whether candidate points to any 1password-cli-cache binary or symlink.
func IsCacheWrapper(candidate string) bool {
	selfPath, _ := os.Executable()
	return isSelfOrCacheWrapper(candidate, evalPath(selfPath))
}

func isSelfOrCacheWrapper(candidate, selfReal string) bool {
	resolved := evalPath(candidate)
	if selfReal != "" && resolved == selfReal {
		return true
	}
	base := strings.ToLower(filepath.Base(resolved))
	if strings.Contains(base, "1password-cli-cache") {
		return true
	}
	if linkTarget, err := os.Readlink(candidate); err == nil {
		if strings.Contains(strings.ToLower(filepath.Base(linkTarget)), "1password-cli-cache") {
			return true
		}
	}
	return false
}

func evalPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs
	}
	return real
}

func isExecutableFile(p string) bool {
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

// Version executes `<bin> --version` with a short timeout and returns the trimmed version string.
func Version(bin string) (string, error) {
	if bin == "" {
		return "", errors.New("empty op binary path")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/cache"
	"github.com/xiaoquanidea/1password-cli-cache/internal/classify"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/opready"
	"github.com/xiaoquanidea/1password-cli-cache/internal/ptyrun"
	"github.com/xiaoquanidea/1password-cli-cache/internal/realop"
	"github.com/xiaoquanidea/1password-cli-cache/internal/sshagent"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
	"github.com/xiaoquanidea/1password-cli-cache/internal/wrapper"
)

var version = cache.DaemonVersion

type statusJSON struct {
	Version          string                    `json:"version"`
	DaemonVersion    string                    `json:"daemon_version"`
	VersionMismatch  bool                      `json:"version_mismatch"`
	Running          bool                      `json:"running"`
	PID              int                       `json:"pid"`
	StartedAt        string                    `json:"started_at"`
	UptimeSecs       int64                     `json:"uptime_seconds"`
	Entries          int                       `json:"entries"`
	TotalBytes       int64                     `json:"total_bytes"`
	Inflight         int                       `json:"inflight"`
	Hits             uint64                    `json:"hits"`
	Misses           uint64                    `json:"misses"`
	TodayHits        uint64                    `json:"today_hits"`
	TodayMisses      uint64                    `json:"today_misses"`
	Socket           string                    `json:"socket"`
	SSHAgentSocket   string                    `json:"ssh_agent_socket,omitempty"`
	SSHAgentActive   bool                      `json:"ssh_agent_active,omitempty"`
	SSHAgentKeys     int                       `json:"ssh_agent_keys,omitempty"`
	SSHConfigManaged bool                      `json:"ssh_config_managed,omitempty"`
	SSHConfigMode    string                    `json:"ssh_config_mode,omitempty"`
	SSHClient        *sshagent.SSHClientInfo   `json:"ssh_client,omitempty"`
	OpPathConflict   string                    `json:"op_path_conflict,omitempty"`
	ConfigPath       string                    `json:"config_path"`
	RealOp           string                    `json:"real_op"`
	RealOpVersion    string                    `json:"real_op_version"`
	KnownOpVersion   string                      `json:"known_op_version"`
	OpVersionChanged bool                        `json:"op_version_changed"`
	OpReadiness      *opready.Status             `json:"op_readiness,omitempty"`
	Config           config.Config               `json:"config"`
	Snapshot         *vaultindex.SnapshotSummary `json:"snapshot,omitempty"`
	LastSnapshotEnd  *cache.SnapshotEndInfo      `json:"last_snapshot_end,omitempty"`
	Catalog          *cache.CatalogInfo          `json:"catalog,omitempty"`
	PreauthProgress  *cache.PreauthProgress      `json:"preauth_progress,omitempty"`
	Items            []cache.CachedItemSummary   `json:"items"`
	Hourly           []cache.HourlyBucket      `json:"hourly"`
	RecentEvents     []cache.ActivityEvent     `json:"recent_events"`
}

type warmupItemResult struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type warmupRunResult struct {
	Total     int                `json:"total"`
	Succeeded int                `json:"succeeded"`
	Failed    int                `json:"failed"`
	Results   []warmupItemResult `json:"results"`
}

func main() {
	prog := filepath.Base(os.Args[0])
	if prog == "op" {
		os.Exit(runOpWrapper(os.Args[1:]))
	}

	if os.Getenv("OP_CACHE_INTERNAL_MODE") == "daemon" {
		runDaemon()
		return
	}

	os.Exit(runCLI(os.Args[1:]))
}

func runOpWrapper(args []string) int {
	realBin, err := realop.Find()
	if err != nil {
		fmt.Fprintf(os.Stderr, "1password-cli-cache: %v\n", err)
		return 127
	}

	cfg := config.Load()
	debug := strings.EqualFold(os.Getenv("OP_CACHE_DEBUG"), "1") || strings.EqualFold(os.Getenv("OP_CACHE_DEBUG"), "true")
	return wrapper.Run(wrapper.Options{
		RealBin: realBin,
		Args:    args,
		Env:     os.Environ(),
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Client:  cache.NewClient(cache.SocketPath()),
		Config:  &cfg,
		UseExec: true,
		Debug:   debug,
	})
}

func runCLI(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 0
	}

	sock := cache.SocketPath()
	client := cache.NewClient(sock)

	switch args[0] {
	case "daemon":
		runDaemon()
		return 0

	case "start":
		if err := client.EnsureRunning(); err != nil {
			fmt.Fprintf(os.Stderr, "1password-cli-cache start failed: %v\n", err)
			return 1
		}
		stats, err := client.Status()
		if err != nil {
			fmt.Fprintf(os.Stderr, "1password-cli-cache started, status error: %v\n", err)
			return 1
		}
		fmt.Printf("1password-cli-cache daemon running (pid=%d, version=%s, ttl=%s, socket=%s)\n",
			stats.PID, stats.DaemonVersion, time.Duration(stats.DefaultTTLSeconds)*time.Second, stats.Socket)
		return 0

	case "stop":
		cfg := config.Load()
		if err := client.Shutdown(); err != nil {
			// If Unix socket connection failed (e.g. Seatbelt EPERM), try SIGTERM via daemon.lock PID
			// and launchd bootout before checking whether the daemon actually stopped.
			signaled := cache.TerminateLockedDaemon(sock)
			cache.BootoutDaemonLaunchd(sock)
			if signaled {
				client.WaitStopped(3 * time.Second)
				// Also poll briefly for daemon.lock release in case socket checks still hit EPERM.
				for i := 0; i < 30; i++ {
					if cache.RestoreSSHAgentDefaultsIfStopped(sock, cfg) {
						fmt.Println("1password-cli-cache daemon stopped and memory shredded.")
						return 0
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
			// Only restore SSH defaults if the daemon is genuinely stopped (never clobber a live daemon's socket).
			cache.RestoreSSHAgentDefaultsIfStopped(sock, cfg)
			fmt.Fprintf(os.Stderr, "1password-cli-cache is not running (%v)\n", err)
			return 0
		}
		client.WaitStopped(3 * time.Second)
		cache.BootoutDaemonLaunchd(sock)
		cache.RestoreSSHAgentDefaultsIfStopped(sock, cfg)
		fmt.Println("1password-cli-cache daemon stopped and memory shredded.")
		return 0

	case "ssh-agent":
		return runSSHAgentCmd(client, sock, args[1:])

	case "restart":
		_ = client.Shutdown()
		client.WaitStopped(3 * time.Second)
		if err := client.EnsureRunning(); err != nil {
			fmt.Fprintf(os.Stderr, "1password-cli-cache restart failed: %v\n", err)
			return 1
		}
		stats, err := client.Status()
		if err != nil {
			fmt.Fprintf(os.Stderr, "1password-cli-cache restarted, status error: %v\n", err)
			return 1
		}
		fmt.Printf("1password-cli-cache daemon restarted (pid=%d, version=%s, ttl=%s, socket=%s)\n",
			stats.PID, stats.DaemonVersion, time.Duration(stats.DefaultTTLSeconds)*time.Second, stats.Socket)
		return 0

	case "status":
		return runStatus(client, sock, args[1:])

	case "stats":
		return runStats(client, sock, args[1:])

	case "config":
		return runConfig(client, args[1:])

	case "preauth":
		return runPreauth(client, args[1:])

	case "_preauth-worker":
		return runPreauthWorker(client, args[1:])

	case "catalog":
		return runCatalog(client, args[1:])

	case "_catalog-worker":
		return runCatalogWorker()

	case "warmup":
		return runWarmup(client, args[1:])

	case "delete":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: 1password-cli-cache delete <entry-id>")
			return 2
		}
		deleted, err := client.Delete(args[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "delete failed: %v\n", err)
			return 1
		}
		if deleted {
			fmt.Printf("Deleted cached entry %s.\n", args[1])
		} else {
			fmt.Printf("Entry %s not found.\n", args[1])
		}
		return 0

	case "delete-index":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: 1password-cli-cache delete-index <item-id>")
			return 2
		}
		deleted, err := client.DeleteSnapshotItem(args[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "delete-index failed: %v\n", err)
			return 1
		}
		if deleted {
			fmt.Printf("Removed %s from encrypted pre-auth index.\n", args[1])
		} else {
			fmt.Printf("Index item %s not found.\n", args[1])
		}
		return 0

	case "doctor":
		return runDoctor(client, sock)

	case "shim":
		return runShim(client, sock, args[1:])

	case "clear":
		reason := "手动清空缓存"
		if len(args) >= 2 && strings.HasPrefix(args[1], "--reason=") {
			reason = strings.TrimPrefix(args[1], "--reason=")
		}
		n, err := client.ClearWithReason(reason)
		if err != nil {
			fmt.Printf("1password-cli-cache is not running (nothing to clear)\n")
			return 0
		}
		fmt.Printf("Cleared %d cached entr(y/ies) and rotated RAM key.\n", n)
		return 0

	case "real":
		realBin, err := realop.Find()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
		fmt.Println(realBin)
		return 0

	case "version", "-v", "--version":
		fmt.Printf("1password-cli-cache %s\n", version)
		return 0

	case "help", "-h", "--help":
		printUsage()
		return 0

	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", args[0])
		printUsage()
		return 2
	}
}

func runStatus(client *cache.Client, sock string, args []string) int {
	asJSON := false
	fast := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		case "--fast":
			fast = true
		}
	}

	readiness := opready.Check()
	realBin := readiness.OpPath
	if realBin == "" {
		realBin, _ = realop.Find()
	}
	cfg := config.Load()

	var realVer string
	if !fast && realBin != "" {
		realVer, _ = realop.Version(realBin)
		if cfg.KnownOpVersion == "" && realVer != "" {
			cfg.KnownOpVersion = realVer
			_ = config.Save(cfg)
			_, _ = client.ReloadConfig()
		}
	} else {
		realVer = cfg.KnownOpVersion
	}

	stats, err := client.Status()
	knownVer := cfg.KnownOpVersion
	if err == nil && stats != nil && stats.Config.KnownOpVersion != "" {
		knownVer = stats.Config.KnownOpVersion
	}
	opChanged := !fast && realVer != "" && knownVer != "" && realVer != knownVer
	running := err == nil && stats != nil
	verMismatch := running && stats.DaemonVersion != "" && stats.DaemonVersion != version

	if asJSON {
		sshCfgMode := sshagent.SSHConfigMode(cache.EffectiveSSHConfigPathForSocket(sock))
		var sshClient *sshagent.SSHClientInfo
		opConflict := ""
		if !fast {
			ci := sshagent.DetectSSHClient()
			sshClient = &ci
			opConflict = detectOpPathConflict()
		}
		out := statusJSON{
			Version:          version,
			VersionMismatch:  verMismatch,
			Running:          running,
			Socket:           sock,
			SSHConfigManaged: sshCfgMode != "",
			SSHConfigMode:    sshCfgMode,
			SSHClient:        sshClient,
			OpPathConflict:   opConflict,
			ConfigPath:       config.Path(),
			RealOp:           realBin,
			RealOpVersion:    realVer,
			KnownOpVersion:   knownVer,
			OpVersionChanged: opChanged,
			OpReadiness:      &readiness,
			Config:           cfg,
			Snapshot:         &vaultindex.SnapshotSummary{Active: false},
			PreauthProgress:  &cache.PreauthProgress{Running: false},
			Items:            []cache.CachedItemSummary{},
			Hourly:           []cache.HourlyBucket{},
			RecentEvents:     []cache.ActivityEvent{},
		}
		if running {
			out.DaemonVersion = stats.DaemonVersion
			out.PID = stats.PID
			out.StartedAt = stats.StartedAt
			out.UptimeSecs = stats.UptimeSeconds
			out.Entries = stats.Entries
			out.TotalBytes = stats.TotalBytes
			out.Inflight = stats.Inflight
			out.Hits = stats.Hits
			out.Misses = stats.Misses
			out.TodayHits = stats.TodayHits
			out.TodayMisses = stats.TodayMisses
			out.Socket = stats.Socket
			out.SSHAgentSocket = stats.SSHAgentSocket
			out.SSHAgentActive = stats.SSHAgentActive
			out.SSHAgentKeys = stats.SSHAgentKeys
			out.SSHConfigManaged = stats.SSHConfigManaged
			out.SSHConfigMode = stats.SSHConfigMode
			out.Config = stats.Config
			if stats.Snapshot != nil {
				out.Snapshot = stats.Snapshot
			}
			if stats.LastSnapshotEnd != nil {
				out.LastSnapshotEnd = stats.LastSnapshotEnd
			}
			if stats.Catalog != nil {
				out.Catalog = stats.Catalog
			}
			if stats.PreauthProgress != nil {
				out.PreauthProgress = stats.PreauthProgress
			}
			if stats.Items != nil {
				out.Items = stats.Items
			}
			if stats.Hourly != nil {
				out.Hourly = stats.Hourly
			}
			if stats.RecentEvents != nil {
				out.RecentEvents = stats.RecentEvents
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}

	if !running {
		fmt.Printf("Status:      stopped\n")
		fmt.Printf("Enabled:     %v\n", cfg.Enabled)
		fmt.Printf("TTL (get):   %s (list: %s)\n", cfg.TTL(), cfg.ListTTL())
		fmt.Printf("Inflight:    %s\n", cfg.InflightTimeout())
		fmt.Printf("Config:      %s\n", config.Path())
		fmt.Printf("Socket:      %s\n", sock)
		if realBin != "" {
			fmt.Printf("Real op:     %s (%s)\n", realBin, realVer)
		}
		if !readiness.Ready {
			fmt.Printf("1Password:   %s\n", readiness.FullMessage())
		}
		if opChanged {
			fmt.Printf("Notice:      official op changed (%s -> %s); unknown flags auto-passthrough\n", knownVer, realVer)
		}
		return 0
	}

	fmt.Printf("Status:      running (v%s)\n", stats.DaemonVersion)
	fmt.Printf("Enabled:     %v\n", stats.Config.Enabled)
	fmt.Printf("PID:         %d\n", stats.PID)
	fmt.Printf("Started:     %s (uptime %s)\n", stats.StartedAt, time.Duration(stats.UptimeSeconds)*time.Second)
	fmt.Printf("TTL (get):   %s (list: %s)\n", time.Duration(stats.DefaultTTLSeconds)*time.Second, stats.Config.ListTTL())
	fmt.Printf("Inflight:    %s\n", stats.Config.InflightTimeout())
	fmt.Printf("Entries:     %d / %d (%d bytes, inflight: %d)\n", stats.Entries, stats.Config.MaxEntries, stats.TotalBytes, stats.Inflight)
	fmt.Printf("Hits/Misses: %d / %d (today: %d / %d)\n", stats.Hits, stats.Misses, stats.TodayHits, stats.TodayMisses)
	fmt.Printf("Lock Clear:  %v (requires menu bar App running)\n", stats.Config.ClearOnScreenLock)
	if stats.Snapshot != nil && stats.Snapshot.Active {
		lockMode := "锁屏清空"
		if stats.Snapshot.KeepOnLock {
			lockMode = "挂机模式（锁屏保留）"
		}
		fmt.Printf("Preauth:     active · %s · %d items (%d vaults, rem %s, %s)\n",
			stats.Snapshot.ScopeLabel, stats.Snapshot.ItemCount, stats.Snapshot.VaultCount,
			time.Duration(stats.Snapshot.RemainingSeconds)*time.Second, lockMode)
	} else if stats.LastSnapshotEnd != nil {
		fmt.Printf("Preauth:     inactive (last ended %s · %s)\n", stats.LastSnapshotEnd.EndedAt, stats.LastSnapshotEnd.Reason)
	}
	fmt.Printf("Config:      %s\n", config.Path())
	fmt.Printf("Socket:      %s\n", stats.Socket)
	if realBin != "" {
		fmt.Printf("Real op:     %s (%s)\n", realBin, realVer)
	}
	if !readiness.Ready {
		fmt.Printf("1Password:   %s\n", readiness.FullMessage())
	}
	if verMismatch {
		fmt.Printf("Warning:     daemon v%s != CLI v%s; run '1password-cli-cache restart'\n", stats.DaemonVersion, version)
	}
	if opChanged {
		fmt.Printf("Notice:      official op changed (%s -> %s); run '1password-cli-cache config ack-op-version' to dismiss\n", knownVer, realVer)
	}
	return 0
}

func runCatalog(client *cache.Client, args []string) int {
	refresh := false
	local := false
	for _, a := range args {
		switch a {
		case "--refresh", "-refresh":
			refresh = true
		case "--local", "-local":
			local = true
		}
	}

	if !local {
		if err := client.EnsureRunning(); err != nil {
			fmt.Fprintf(os.Stderr, "启动后台守护进程失败：%v\n", err)
			return 1
		}
		cat, err := client.FetchCatalog(refresh)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
		if cat.Vaults == nil {
			cat.Vaults = []string{}
		}
		if cat.Tags == nil {
			cat.Tags = []string{}
		}
		enc := json.NewEncoder(os.Stdout)
		_ = enc.Encode(cat)
		return 0
	}

	if readiness := opready.Check(); !readiness.Ready {
		fmt.Fprintln(os.Stderr, readiness.FullMessage())
		return 1
	}

	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot determine self binary: %v\n", err)
		return 1
	}
	if resolved, rerr := filepath.EvalSymlinks(self); rerr == nil {
		self = resolved
	}

	env := append(os.Environ(), "OP_CACHE_ACTIVE=1")
	outBytes, ptyLog, runErr := ptyrun.RunCommandInSharedPTYWithGuard(self, []string{"_catalog-worker"}, env, opready.DetectInteractivePrompt)
	if runErr != nil {
		msg := strings.TrimSpace(strings.ReplaceAll(ptyLog, "\r", ""))
		if msg != "" {
			fmt.Fprintln(os.Stderr, msg)
		} else {
			fmt.Fprintf(os.Stderr, "读取 1Password 列表失败：%v\n", runErr)
		}
		return 1
	}
	if len(outBytes) > 0 {
		_, _ = os.Stdout.Write(outBytes)
	}
	return 0
}

func runCatalogWorker() int {
	readiness := opready.Check()
	if !readiness.Ready {
		fmt.Fprintln(os.Stderr, readiness.FullMessage())
		return 1
	}
	realBin, err := realop.Find()
	if err != nil {
		fmt.Fprintf(os.Stderr, "找不到官方 op 命令：%v\n", err)
		return 1
	}

	// Strip OP_VAULT so catalog always returns the full account's vaults and tags,
	// and pass OP_BIOMETRIC_UNLOCK_ENABLED=true in desktop_app mode so macOS TCC
	// blocks on 1Password's settings.json never break Desktop App IPC.
	opEnv := buildCatalogOpEnv(os.Environ(), readiness)

	runRealOp := func(timeout time.Duration, opArgs ...string) ([]byte, string, error) {
		return runRealOpWithPromptGuard(realBin, opEnv, timeout, opArgs...)
	}

	vaultsRaw, errText, err := runRealOp(90*time.Second, "vault", "list", "--format", "json")
	if err != nil {
		msg := friendlyOpError(errText)
		if msg == "" {
			msg = friendlyOpError(err.Error())
		}
		if msg == "已取消指纹授权" {
			fmt.Fprintln(os.Stderr, msg)
		} else {
			fmt.Fprintf(os.Stderr, "读取保险库列表失败：%s\n", msg)
		}
		return 1
	}

	vaults, err := vaultindex.ParseVaults(vaultsRaw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析保险库列表失败：%v\n", err)
		return 1
	}

	vaultSet := make(map[string]struct{}, len(vaults))
	tagSet := make(map[string]struct{})
	for _, v := range vaults {
		if name := strings.TrimSpace(v.Name); name != "" {
			vaultSet[name] = struct{}{}
		}
	}

	// Fetch non-sensitive item metadata list in the same unlocked PTY to collect all tag names.
	itemsRaw, _, iErr := runRealOp(45*time.Second, "item", "list", "--format", "json")
	if iErr == nil {
		if summaries, perr := vaultindex.ParseItemSummaries(itemsRaw); perr == nil {
			for _, it := range summaries {
				if name := strings.TrimSpace(it.VaultName); name != "" {
					vaultSet[name] = struct{}{}
				}
				for _, t := range it.Tags {
					if t = strings.TrimSpace(t); t != "" {
						tagSet[t] = struct{}{}
					}
				}
			}
		}
	} else if len(vaults) > 0 {
		// Best-effort per-vault fallback when bulk item list fails on a restricted vault.
		for _, v := range vaults {
			rawV, _, vErr := runRealOp(20*time.Second, "item", "list", "--format", "json", "--vault", v.ID)
			if vErr != nil {
				continue
			}
			if summaries, perr := vaultindex.ParseItemSummaries(rawV); perr == nil {
				for _, it := range summaries {
					for _, t := range it.Tags {
						if t = strings.TrimSpace(t); t != "" {
							tagSet[t] = struct{}{}
						}
					}
				}
			}
		}
	}

	sortedKeys := func(m map[string]struct{}) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Slice(out, func(i, j int) bool {
			li := strings.ToLower(out[i])
			lj := strings.ToLower(out[j])
			if li == lj {
				return out[i] < out[j]
			}
			return li < lj
		})
		return out
	}

	cat := cache.CatalogInfo{
		Vaults: sortedKeys(vaultSet),
		Tags:   sortedKeys(tagSet),
	}
	_ = json.NewEncoder(os.Stdout).Encode(cat)
	return 0
}

func runPreauth(client *cache.Client, args []string) int {
	if len(args) > 0 && args[0] == "cancel" {
		if err := client.CancelPreauth(); err != nil {
			fmt.Fprintf(os.Stderr, "取消预授权失败：%v\n", err)
			return 1
		}
		fmt.Println("已取消预授权")
		return 0
	}

	// If --detach is passed (used by the macOS GUI App), delegate execution to the
	// background daemon (PPID=1, clean env) so 1Password Desktop App's ancestor
	// validation never blocks GUI-spawned `op` calls.
	for _, a := range args {
		if a == "--detach" || a == "-detach" {
			cfg := config.Load()
			fs := flag.NewFlagSet("preauth", flag.ContinueOnError)
			scope := fs.String("scope", cfg.PreauthScope, "")
			ttlRaw := fs.String("ttl", "", "")
			vaultFilter := fs.String("vault", "", "")
			tagsRaw := fs.String("tags", "", "")
			keepOnLock := fs.Bool("keep-on-lock", cfg.PreauthKeepOnLock, "")
			concurrency := fs.Int("concurrency", 0, "")
			fullReload := fs.Bool("full", false, "")
			_ = fs.Bool("detach", true, "")
			_ = fs.Bool("json", false, "")
			if err := fs.Parse(args); err != nil {
				return 2
			}
			if err := client.EnsureRunning(); err != nil {
				fmt.Fprintf(os.Stderr, "启动后台守护进程失败：%v\n", err)
				return 1
			}
			keepVal := *keepOnLock
			ttlArg := strings.TrimSpace(*ttlRaw)
			if ttlArg == "" {
				ttlArg = fmt.Sprintf("%d", cfg.PreauthTTLSeconds)
			}
			if err := client.StartPreauth(cache.PreauthRequest{
				Scope:       *scope,
				TTL:         ttlArg,
				Vault:       *vaultFilter,
				Tags:        *tagsRaw,
				KeepOnLock:  &keepVal,
				Concurrency: *concurrency,
				Full:        *fullReload,
			}); err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				return 1
			}
			return 0
		}
	}

	if readiness := opready.Check(); !readiness.Ready {
		fmt.Fprintln(os.Stderr, readiness.FullMessage())
		return 1
	}

	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot determine self binary: %v\n", err)
		return 1
	}
	if resolved, rerr := filepath.EvalSymlinks(self); rerr == nil {
		self = resolved
	}

	workerArgs := append([]string{"_preauth-worker"}, args...)
	env := append(os.Environ(), "OP_CACHE_ACTIVE=1")
	outBytes, ptyLog, runErr := ptyrun.RunCommandInSharedPTYWithGuard(self, workerArgs, env, opready.DetectInteractivePrompt)
	if len(outBytes) > 0 {
		_, _ = os.Stdout.Write(outBytes)
	}
	if runErr != nil {
		msg := strings.TrimSpace(strings.ReplaceAll(ptyLog, "\r", ""))
		if msg != "" {
			fmt.Fprintln(os.Stderr, msg)
		} else {
			fmt.Fprintf(os.Stderr, "预授权未完成：%v\n", runErr)
		}
		return 1
	}
	return 0
}

func runPreauthWorker(client *cache.Client, args []string) int {
	cfg := config.Load()
	fs := flag.NewFlagSet("preauth", flag.ContinueOnError)
	scope := fs.String("scope", cfg.PreauthScope, "preset scope: work, dev, or all (always excludes bank/card/ID)")
	ttlRaw := fs.String("ttl", "", "duration e.g. 4h, 8h, 3d, 7d (defaults to config preauth_ttl_seconds)")
	vaultFilter := fs.String("vault", "", "optional vault name or ID filter")
	tagsRaw := fs.String("tags", "", "optional comma-separated tags filter")
	keepOnLock := fs.Bool("keep-on-lock", cfg.PreauthKeepOnLock, "keep encrypted RAM snapshot across Mac screen-lock until expiry")
	concurrency := fs.Int("concurrency", 6, "parallel op item get workers inside shared PTY (1-12)")
	fullReload := fs.Bool("full", false, "force full reload instead of incremental diff")
	asJSON := fs.Bool("json", false, "output JSON summary")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if !cfg.Enabled {
		fmt.Fprintln(os.Stderr, "缓存当前已暂停，请先启用缓存后再执行一键预授权")
		return 1
	}

	ttlSecs := cfg.PreauthTTLSeconds
	if strings.TrimSpace(*ttlRaw) != "" {
		parsed, err := config.ParseDurationSeconds(*ttlRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid --ttl: %v\n", err)
			return 2
		}
		if parsed > config.MaxPreauthTTLSeconds {
			parsed = config.MaxPreauthTTLSeconds
		}
		ttlSecs = parsed
	}

	workers := *concurrency
	if workers < 1 {
		workers = 1
	} else if workers > 12 {
		workers = 12
	}

	readiness := opready.Check()
	if !readiness.Ready {
		fmt.Fprintln(os.Stderr, readiness.FullMessage())
		return 1
	}

	realBin, err := realop.Find()
	if err != nil {
		fmt.Fprintf(os.Stderr, "找不到官方 op 命令：%v\n", err)
		return 1
	}
	if err := client.EnsureRunning(); err != nil {
		fmt.Fprintf(os.Stderr, "启动后台守护进程失败：%v\n", err)
		return 1
	}

	categories := vaultindex.PresetCategories(*scope)
	var tagsFilter []string
	for _, t := range strings.Split(*tagsRaw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			tagsFilter = append(tagsFilter, t)
		}
	}

	scopeLabel := vaultindex.ScopeDisplayName(*scope)
	if vf := strings.TrimSpace(*vaultFilter); vf != "" {
		scopeLabel += " · 库:" + vf
	}
	if len(tagsFilter) > 0 {
		scopeLabel += " · 标签:" + strings.Join(tagsFilter, ",")
	}

	defer client.ReportPreauthProgress(cache.PreauthProgress{Running: false})
	client.ReportPreauthProgress(cache.PreauthProgress{
		Running: true,
		Phase:   "waiting_auth",
		Scope:   scopeLabel,
	})

	// Strip OP_VAULT from child op env when --vault was not explicitly passed so a stray
	// shell OP_VAULT never silently narrows a full-account preauth snapshot, and inject
	// OP_BIOMETRIC_UNLOCK_ENABLED=true in desktop_app mode to bypass macOS TCC blocks on
	// 1Password's settings.json.
	opEnv := buildPreauthOpEnv(os.Environ(), *vaultFilter, readiness)

	// Helper: run official `op` with bounded timeout inheriting our controlling PTY
	// while capturing clean stdout directly into an isolated RAM buffer and aborting
	// immediately if `op` falls back to an interactive terminal prompt.
	runRealOp := func(timeout time.Duration, opArgs ...string) ([]byte, string, error) {
		return runRealOpWithPromptGuard(realBin, opEnv, timeout, opArgs...)
	}

	// Step 1: Unlock PTY session once via `op vault list --format json` (up to 120s for human Touch ID).
	vaultsRaw, errText, err := runRealOp(120*time.Second, "vault", "list", "--format", "json")
	if err != nil {
		msg := friendlyOpError(errText)
		if msg == "" {
			msg = friendlyOpError(err.Error())
		}
		if msg == "已取消指纹授权" {
			fmt.Fprintln(os.Stderr, msg)
		} else {
			fmt.Fprintf(os.Stderr, "预授权未完成：%s\n", msg)
		}
		return 1
	}

	// Best-effort: also warm `op whoami` and `op account list` in the same unlocked PTY
	// (0 extra Touch ID, ~0.2s) so agents checking login status never stall.
	var whoamiRaw, accountsRaw []byte
	if wOut, _, wErr := runRealOp(15*time.Second, "whoami", "--format", "json"); wErr == nil {
		whoamiRaw = bytes.TrimSpace(wOut)
	}
	if aOut, _, aErr := runRealOp(15*time.Second, "account", "list", "--format", "json"); aErr == nil {
		accountsRaw = bytes.TrimSpace(aOut)
	}

	client.ReportPreauthProgress(cache.PreauthProgress{
		Running: true,
		Phase:   "fetching",
		Scope:   scopeLabel,
		Loaded:  0,
		Total:   0,
	})

	// Step 2: Fetch non-sensitive item list for the allowed categories.
	// Includes automatic retry + per-vault fallback so a transient IPC hiccup or a single
	// unreachable shared vault never aborts the entire preauth run.
	listArgs := []string{"item", "list", "--format", "json", "--categories", strings.Join(categories, ",")}
	vfTrimmed := strings.TrimSpace(*vaultFilter)
	if vfTrimmed != "" {
		listArgs = append(listArgs, "--vault", vfTrimmed)
	}
	if len(tagsFilter) > 0 {
		listArgs = append(listArgs, "--tags", strings.Join(tagsFilter, ","))
	}

	var summaries []vaultindex.ItemMeta
	var incompleteVaults []vaultindex.IncompleteScope

	itemsRaw, errText, err := runRealOp(60*time.Second, listArgs...)
	if err != nil {
		time.Sleep(600 * time.Millisecond)
		itemsRaw, errText, err = runRealOp(60*time.Second, listArgs...)
	}
	if err == nil {
		summaries, err = vaultindex.ParseItemSummaries(itemsRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "解析条目列表失败：%v\n", err)
			return 1
		}
	} else if vfTrimmed == "" {
		// Fall back to listing vault-by-vault using the vaults already fetched in Step 1.
		vaults, verr := vaultindex.ParseVaults(vaultsRaw)
		if verr == nil && len(vaults) > 0 {
			type vaultResult struct {
				items []vaultindex.ItemMeta
				ok    bool
			}
			results := make([]vaultResult, len(vaults))
			vWorkers := 4
			if vWorkers > len(vaults) {
				vWorkers = len(vaults)
			}
			vJobs := make(chan int, len(vaults))
			for idx := range vaults {
				vJobs <- idx
			}
			close(vJobs)
			var vwg sync.WaitGroup
			for i := 0; i < vWorkers; i++ {
				vwg.Add(1)
				go func() {
					defer vwg.Done()
					for idx := range vJobs {
						vArgs := append(append([]string(nil), listArgs...), "--vault", vaults[idx].ID)
						rawV, _, vErr := runRealOp(45*time.Second, vArgs...)
						if vErr != nil {
							time.Sleep(400 * time.Millisecond)
							rawV, _, vErr = runRealOp(45*time.Second, vArgs...)
						}
						if vErr != nil {
							continue
						}
						parsedV, pErr := vaultindex.ParseItemSummaries(rawV)
						if pErr != nil {
							continue
						}
						results[idx] = vaultResult{items: parsedV, ok: true}
					}
				}()
			}
			vwg.Wait()

			seen := make(map[string]struct{})
			succeededVaults := 0
			for vIdx, vr := range results {
				if !vr.ok {
					incompleteVaults = append(incompleteVaults, vaultindex.IncompleteScope{
						VaultID:   vaults[vIdx].ID,
						VaultName: vaults[vIdx].Name,
					})
					continue
				}
				succeededVaults++
				for _, it := range vr.items {
					if _, dup := seen[it.ID]; dup {
						continue
					}
					seen[it.ID] = struct{}{}
					summaries = append(summaries, it)
				}
			}
			if succeededVaults == 0 {
				msg := friendlyOpError(errText)
				if msg == "" {
					msg = friendlyOpError(err.Error())
				}
				fmt.Fprintf(os.Stderr, "获取条目清单失败：%s\n", msg)
				return 1
			}
		} else {
			msg := friendlyOpError(errText)
			if msg == "" {
				msg = friendlyOpError(err.Error())
			}
			fmt.Fprintf(os.Stderr, "获取条目清单失败：%s\n", msg)
			return 1
		}
	} else {
		msg := friendlyOpError(errText)
		if msg == "" {
			msg = friendlyOpError(err.Error())
		}
		fmt.Fprintf(os.Stderr, "获取条目清单失败：%s\n", msg)
		return 1
	}

	accountScope := vaultindex.AccountScopeKey(nil, os.Environ())
	total := len(summaries)

	// Step 2.5: Incremental sync diff — if an active snapshot with the same scope already
	// exists in daemon RAM and --full was not requested, reuse unchanged items directly
	// inside daemon memory (0 `op item get` calls for unchanged items, 0 secret export!).
	var reuseIDs []string
	toFetch := summaries
	if !*fullReload && total > 0 {
		if prevMeta, merr := client.GetSnapshotMeta(); merr == nil && prevMeta != nil && prevMeta.Active {
			reuseIDs, toFetch = diffIncrementalPreauth(
				summaries,
				prevMeta,
				strings.ToLower(strings.TrimSpace(*scope)),
				vfTrimmed,
				tagsFilter,
				accountScope,
			)
		}
	}

	client.ReportPreauthProgress(cache.PreauthProgress{
		Running: true,
		Phase:   "fetching",
		Scope:   scopeLabel,
		Loaded:  len(reuseIDs),
		Total:   total,
	})

	// Step 3: Fetch full JSON only for new/changed items concurrently inside our shared PTY session.
	fullMap := make(map[string][]byte, len(toFetch))
	defer func() {
		for k, b := range fullMap {
			for i := range b {
				b[i] = 0
			}
			delete(fullMap, k)
		}
	}()

	var failedCount atomic.Int64
	var lastFetchErrMu sync.Mutex
	var lastFetchErr string

	if len(toFetch) > 0 {
		var mapMu sync.Mutex
		var loadedCount atomic.Int64
		loadedCount.Store(int64(len(reuseIDs)))
		var lastReportMu sync.Mutex
		lastReportAt := time.Now()

		reportProgress := func(force bool) {
			cur := int(loadedCount.Load())
			lastReportMu.Lock()
			if !force && time.Since(lastReportAt) < 250*time.Millisecond {
				lastReportMu.Unlock()
				return
			}
			lastReportAt = time.Now()
			lastReportMu.Unlock()
			client.ReportPreauthProgress(cache.PreauthProgress{
				Running: true,
				Phase:   "fetching",
				Scope:   scopeLabel,
				Loaded:  cur,
				Total:   total,
			})
		}

		// Batch items and stream via `op item get - --format json` across `workers` concurrent
		// processes, dramatically cutting per-item `op` process startup + IPC handshake overhead
		// while preserving gentle concurrency and live item-by-item progress updates.
		type batchVaultSpec struct {
			ID string `json:"id"`
		}
		type batchItemSpec struct {
			ID    string          `json:"id"`
			Vault *batchVaultSpec `json:"vault,omitempty"`
		}

		fetchSingleItem := func(it vaultindex.ItemMeta) {
			getArgs := []string{"item", "get", it.ID, "--format", "json"}
			if it.VaultID != "" {
				getArgs = append(getArgs, "--vault", it.VaultID)
			}
			rawItem, errOut, gerr := runRealOp(30*time.Second, getArgs...)
			if gerr != nil || len(bytes.TrimSpace(rawItem)) == 0 {
				time.Sleep(350 * time.Millisecond)
				rawItem, errOut, gerr = runRealOp(30*time.Second, getArgs...)
			}
			if gerr == nil && len(bytes.TrimSpace(rawItem)) > 0 {
				parsed, perr := vaultindex.ParseItemStream(rawItem)
				for idx := range rawItem {
					rawItem[idx] = 0
				}
				if perr == nil && len(parsed) > 0 {
					mapMu.Lock()
					for id, sanitized := range parsed {
						fullMap[id] = sanitized
					}
					mapMu.Unlock()
				} else {
					failedCount.Add(1)
					if perr != nil {
						lastFetchErrMu.Lock()
						lastFetchErr = perr.Error()
						lastFetchErrMu.Unlock()
					}
				}
			} else {
				for idx := range rawItem {
					rawItem[idx] = 0
				}
				failedCount.Add(1)
				lastFetchErrMu.Lock()
				if errOut != "" {
					lastFetchErr = errOut
				} else if gerr != nil {
					lastFetchErr = gerr.Error()
				}
				lastFetchErrMu.Unlock()
			}
			loadedCount.Add(1)
			reportProgress(false)
		}

		runBatchStream := func(batch []vaultindex.ItemMeta) {
			specs := make([]batchItemSpec, 0, len(batch))
			batchIDSet := make(map[string]struct{}, len(batch))
			for _, it := range batch {
				sp := batchItemSpec{ID: it.ID}
				if it.VaultID != "" {
					sp.Vault = &batchVaultSpec{ID: it.VaultID}
				}
				specs = append(specs, sp)
				batchIDSet[it.ID] = struct{}{}
			}
			stdinPayload, merr := json.Marshal(specs)
			if merr != nil {
				for _, it := range batch {
					fetchSingleItem(it)
				}
				return
			}

			timeout := time.Duration(len(batch)) * 2 * time.Second
			if timeout < 45*time.Second {
				timeout = 45 * time.Second
			}
			if timeout > 120*time.Second {
				timeout = 120 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()

			cmd := exec.CommandContext(ctx, realBin, "item", "get", "-", "--format", "json")
			cmd.Env = opEnv
			cmd.Stdin = bytes.NewReader(stdinPayload)
			var errBuf bytes.Buffer
			cmd.Stderr = &errBuf
			stdoutPipe, perr := cmd.StdoutPipe()
			if perr != nil {
				for _, it := range batch {
					fetchSingleItem(it)
				}
				return
			}
			if serr := cmd.Start(); serr != nil {
				for _, it := range batch {
					fetchSingleItem(it)
				}
				return
			}

			seenIDs := make(map[string]bool, len(batch))
			_ = streamJSONObjects(stdoutPipe, func(rawObj json.RawMessage) {
				var idHeader struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(rawObj, &idHeader)
				parsed, parseErr := vaultindex.ParseItemStream(rawObj)
				for idx := range rawObj {
					rawObj[idx] = 0
				}
				if parseErr == nil {
					if idHeader.ID != "" {
						if _, inBatch := batchIDSet[idHeader.ID]; inBatch && !seenIDs[idHeader.ID] {
							seenIDs[idHeader.ID] = true
							loadedCount.Add(1)
							reportProgress(false)
						}
					}
					if len(parsed) > 0 {
						newlySeen := false
						mapMu.Lock()
						for id, sanitized := range parsed {
							fullMap[id] = sanitized
							if _, inBatch := batchIDSet[id]; inBatch && !seenIDs[id] {
								seenIDs[id] = true
								loadedCount.Add(1)
								newlySeen = true
							}
						}
						mapMu.Unlock()
						if newlySeen {
							reportProgress(false)
						}
					}
				}
			})
			_ = cmd.Wait()

			// Any items not returned by the batch command cleanly fall back to per-item fetch.
			for _, it := range batch {
				if !seenIDs[it.ID] {
					fetchSingleItem(it)
				}
			}
		}

		fetchTotal := len(toFetch)
		wCount := workers
		if wCount > fetchTotal {
			wCount = fetchTotal
		}
		batchSize := computePreauthBatchSize(fetchTotal, wCount)

		var batches [][]vaultindex.ItemMeta
		for start := 0; start < fetchTotal; start += batchSize {
			end := start + batchSize
			if end > fetchTotal {
				end = fetchTotal
			}
			batches = append(batches, toFetch[start:end])
		}

		batchJobs := make(chan []vaultindex.ItemMeta, len(batches))
		for _, b := range batches {
			batchJobs <- b
		}
		close(batchJobs)

		if wCount > len(batches) {
			wCount = len(batches)
		}
		var wg sync.WaitGroup
		for i := 0; i < wCount; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for batch := range batchJobs {
					if len(batch) == 1 {
						fetchSingleItem(batch[0])
					} else {
						runBatchStream(batch)
					}
				}
			}()
		}
		wg.Wait()
		reportProgress(true)
	}

	if total > 0 && len(fullMap) == 0 && len(reuseIDs) == 0 {
		msg := "所有条目拉取失败，未写入缓存索引"
		if cleaned := friendlyOpError(lastFetchErr); cleaned != "" {
			msg += "：" + cleaned
		}
		fmt.Fprintln(os.Stderr, msg)
		return 1
	}

	client.ReportPreauthProgress(cache.PreauthProgress{
		Running: true,
		Phase:   "saving",
		Scope:   scopeLabel,
		Loaded:  len(fullMap) + len(reuseIDs),
		Total:   total,
	})

	callerHint := "终端 · 预授权"
	if os.Getenv("OP_PREAUTH_SOURCE") == "app" {
		callerHint = "本应用 · 预授权"
	}

	payload := &vaultindex.SnapshotPayload{
		Scope:            strings.ToLower(strings.TrimSpace(*scope)),
		ScopeLabel:       scopeLabel,
		CallerHint:       callerHint,
		Categories:       categories,
		VaultFilter:      vfTrimmed,
		TagsFilter:       tagsFilter,
		AccountScope:     accountScope,
		TTLSeconds:       ttlSecs,
		KeepOnLock:       *keepOnLock,
		Incomplete:       len(incompleteVaults) > 0,
		IncompleteVaults: incompleteVaults,
		FailedCount:      int(failedCount.Load()),
		VaultsRaw:        append([]byte(nil), bytes.TrimSpace(vaultsRaw)...),
		WhoamiRaw:        append([]byte(nil), whoamiRaw...),
		AccountsRaw:      append([]byte(nil), accountsRaw...),
		ItemSummaries:    summaries,
		ItemFullJSONs:    fullMap,
		ReuseIDs:         reuseIDs,
	}

	summary, err := client.PutSnapshot(payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "写入加密内存索引失败：%v\n", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(summary)
		return 0
	}

	if len(reuseIDs) > 0 {
		fmt.Printf("增量同步完成：%s（更新 %d 条，复用 %d 条）\n", summary.ScopeLabel, len(fullMap), len(reuseIDs))
	} else {
		fmt.Printf("一键预授权完成：%s\n", summary.ScopeLabel)
	}
	fmt.Printf("  已装入加密内存：%d 条（%d 个保险库，%d 字节）\n", summary.ItemCount, summary.VaultCount, summary.TotalBytes)
	fmt.Printf("  有效期：%s，锁屏保留（挂机模式）：%v\n", time.Duration(summary.TTLSeconds)*time.Second, summary.KeepOnLock)
	return 0
}

// runRealOpWithPromptGuard executes official `op` inside the caller's shared controlling PTY
// while streaming stderr so interactive terminal prompts (e.g. when Desktop App CLI integration
// is off or no accounts are configured) abort immediately instead of stalling for 120s.
func runRealOpWithPromptGuard(realBin string, opEnv []string, timeout time.Duration, opArgs ...string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var outBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, realBin, opArgs...)
	cmd.Env = opEnv
	cmd.Stdin = os.Stdin
	cmd.Stdout = &outBuf
	cmd.WaitDelay = 1 * time.Second

	stderrPipe, perr := cmd.StderrPipe()
	if perr != nil {
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		err := cmd.Run()
		if ctx.Err() == context.DeadlineExceeded {
			return outBuf.Bytes(), "等待 1Password 授权或响应超时", ctx.Err()
		}
		return outBuf.Bytes(), strings.TrimSpace(errBuf.String()), err
	}

	if err := cmd.Start(); err != nil {
		return nil, "", err
	}

	var errBuf bytes.Buffer
	var promptMu sync.Mutex
	var promptReason string
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		tmp := make([]byte, 4096)
		triggered := false
		for {
			nr, rerr := stderrPipe.Read(tmp)
			if nr > 0 {
				errBuf.Write(tmp[:nr])
				if !triggered {
					if reason, matched := opready.DetectInteractivePrompt(errBuf.String()); matched {
						triggered = true
						promptMu.Lock()
						promptReason = reason
						promptMu.Unlock()
						cancel()
					}
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	<-stderrDone
	err := cmd.Wait()

	promptMu.Lock()
	reason := promptReason
	promptMu.Unlock()
	if reason != "" {
		return outBuf.Bytes(), reason, errors.New(reason)
	}
	if ctx.Err() == context.DeadlineExceeded {
		return outBuf.Bytes(), "等待 1Password 授权或响应超时", ctx.Err()
	}
	return outBuf.Bytes(), strings.TrimSpace(errBuf.String()), err
}

// friendlyOpError turns raw 1Password CLI stderr (e.g. "[ERROR] 2026/12/10 20:26:04 authorization prompt dismissed...")
// into concise, user-friendly Chinese messages.
func friendlyOpError(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip leading `[ERROR] YYYY/MM/DD HH:MM:SS ` prefix emitted by official `op`.
	if strings.HasPrefix(s, "[ERROR]") {
		rest := strings.TrimSpace(strings.TrimPrefix(s, "[ERROR]"))
		// Drop optional `YYYY/MM/DD HH:MM:SS ` timestamp prefix.
		parts := strings.SplitN(rest, " ", 3)
		if len(parts) == 3 && len(parts[0]) == 10 && parts[0][4] == '/' && parts[0][7] == '/' &&
			len(parts[1]) == 8 && parts[1][2] == ':' && parts[1][5] == ':' {
			rest = strings.TrimSpace(parts[2])
		}
		s = rest
	}
	if promptMsg, matched := opready.DetectInteractivePrompt(s); matched {
		return promptMsg
	}
	lower := strings.ToLower(s)
	switch {
	case strings.Contains(lower, "authorization prompt dismissed") ||
		strings.Contains(lower, "user canceled") ||
		strings.Contains(lower, "user cancelled") ||
		strings.Contains(lower, "canceled by user") ||
		strings.Contains(lower, "cancelled by user") ||
		strings.Contains(s, "已取消指纹授权"):
		return "已取消指纹授权"
	case strings.Contains(lower, "cannot connect to 1password") ||
		strings.Contains(lower, "1password desktop app") ||
		strings.Contains(lower, "app integration") ||
		strings.Contains(lower, "cli integration"):
		return "未连接到 1Password 桌面端，请确认 1Password 已打开并开启 CLI 集成"
	case strings.Contains(lower, "not signed in") ||
		strings.Contains(lower, "no accounts"):
		return "请先在 1Password 桌面端解锁登录"
	case strings.Contains(lower, "deadline exceeded") ||
		strings.Contains(lower, "timed out") ||
		strings.Contains(lower, "timeout"):
		return "等待指纹授权超时，请重试"
	}
	return s
}

func buildPreauthOpEnv(baseEnv []string, vaultFilter string, readiness opready.Status) []string {
	opEnv := make([]string, 0, len(baseEnv)+2)
	stripVault := strings.TrimSpace(vaultFilter) == ""
	for _, kv := range baseEnv {
		if stripVault && strings.HasPrefix(kv, "OP_VAULT=") {
			continue
		}
		opEnv = append(opEnv, kv)
	}
	opEnv = append(opEnv, "OP_CACHE_ACTIVE=1")
	return readiness.ApplyBiometricUnlockEnv(opEnv)
}

func buildCatalogOpEnv(baseEnv []string, readiness opready.Status) []string {
	return buildPreauthOpEnv(baseEnv, "", readiness)
}

// diffIncrementalPreauth compares the fresh `op item list` summaries against the daemon's
// active snapshot fingerprints and partitions them into unchanged IDs (reused in daemon RAM)
// and items that need to be fetched (new or modified).
func diffIncrementalPreauth(
	summaries []vaultindex.ItemMeta,
	prev *vaultindex.SnapshotMeta,
	scope, vaultFilter string,
	tagsFilter []string,
	accountScope string,
) (reuseIDs []string, toFetch []vaultindex.ItemMeta) {
	if prev == nil || !prev.Active {
		return nil, summaries
	}
	if !strings.EqualFold(strings.TrimSpace(prev.Scope), strings.TrimSpace(scope)) {
		return nil, summaries
	}
	if strings.TrimSpace(prev.VaultFilter) != strings.TrimSpace(vaultFilter) {
		return nil, summaries
	}
	if prev.AccountScope != accountScope {
		return nil, summaries
	}
	if !sameStringSet(prev.TagsFilter, tagsFilter) {
		return nil, summaries
	}

	prevByID := make(map[string]vaultindex.SnapshotItemFingerprint, len(prev.Items))
	for _, fp := range prev.Items {
		prevByID[fp.ID] = fp
	}

	toFetch = make([]vaultindex.ItemMeta, 0, len(summaries))
	for _, it := range summaries {
		old, ok := prevByID[it.ID]
		hasVersionMarker := it.Version > 0 || it.UpdatedAt != ""
		if ok && hasVersionMarker &&
			old.Version == it.Version &&
			old.UpdatedAt == it.UpdatedAt &&
			old.VaultID == it.VaultID &&
			old.Title == it.Title &&
			old.Category == it.Category {
			reuseIDs = append(reuseIDs, it.ID)
		} else {
			toFetch = append(toFetch, it)
		}
	}
	return reuseIDs, toFetch
}

func sameStringSet(a, b []string) bool {
	norm := func(in []string) []string {
		out := make([]string, 0, len(in))
		for _, s := range in {
			if t := strings.ToLower(strings.TrimSpace(s)); t != "" {
				out = append(out, t)
			}
		}
		sort.Strings(out)
		return out
	}
	na, nb := norm(a), norm(b)
	if len(na) != len(nb) {
		return false
	}
	for i := range na {
		if na[i] != nb[i] {
			return false
		}
	}
	return true
}

// computePreauthBatchSize picks how many items each `op item get - --format json`
// invocation fetches in a single process, balancing process-launch amortization
// against smooth work-stealing across concurrent workers.
func computePreauthBatchSize(total, workers int) int {
	if total <= 0 {
		return 1
	}
	if workers < 1 {
		workers = 1
	}
	batchSize := (total + workers - 1) / workers
	if batchSize > 20 {
		batchSize = 20
	}
	if batchSize < 4 {
		batchSize = 4
	}
	if batchSize > total {
		batchSize = total
	}
	return batchSize
}

// streamJSONObjects reads a stream of top-level JSON objects from r — supporting
// both concatenated/NDJSON objects (`{...}\n{...}`) and a JSON array (`[{...},{...}]`)
// — invoking onItem immediately as each object finishes decoding.
func streamJSONObjects(r io.Reader, onItem func(json.RawMessage)) error {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		b, err := br.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			continue
		}
		if err := br.UnreadByte(); err != nil {
			return err
		}
		dec := json.NewDecoder(br)
		if b == '[' {
			tok, err := dec.Token()
			if err != nil {
				return err
			}
			if delim, ok := tok.(json.Delim); !ok || delim != '[' {
				return fmt.Errorf("unexpected JSON token %v", tok)
			}
			for dec.More() {
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return err
				}
				if len(bytes.TrimSpace(raw)) > 0 {
					onItem(raw)
				}
			}
			_, _ = dec.Token()
			return nil
		}
		for {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				if errors.Is(err, io.EOF) {
					return nil
				}
				return err
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				onItem(raw)
			}
		}
	}
}

func runWarmup(client *cache.Client, args []string) int {
	sub := "run"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub = args[0]
		rest = args[1:]
	}

	switch sub {
	case "list":
		cfg := config.Load()
		asJSON := len(rest) > 0 && rest[0] == "--json"
		if asJSON {
			items := cfg.WarmupItems
			if items == nil {
				items = []config.WarmupItem{}
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(items)
			return 0
		}
		if len(cfg.WarmupItems) == 0 {
			fmt.Println("No warmup items configured.")
			return 0
		}
		for _, it := range cfg.WarmupItems {
			state := "on"
			if !it.Enabled {
				state = "off"
			}
			fmt.Printf("[%s] %s  %-18s  op %s\n", state, it.ID, it.Label, strings.Join(it.Args, " "))
		}
		return 0

	case "add":
		fs := flag.NewFlagSet("warmup add", flag.ContinueOnError)
		label := fs.String("label", "", "display label for this warmup item")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		opArgs := fs.Args()
		if len(opArgs) > 0 && opArgs[0] == "op" {
			opArgs = opArgs[1:]
		}
		if len(opArgs) == 0 {
			fmt.Fprintln(os.Stderr, "usage: 1password-cli-cache warmup add --label <name> -- <op args...>")
			return 2
		}
		dec := classify.Analyze(opArgs, nil)
		if dec.Action != classify.ActionCacheable {
			fmt.Fprintf(os.Stderr, "warmup only accepts cacheable read-only commands (got %s for %q)\n", dec.Action.String(), strings.Join(opArgs, " "))
			return 2
		}
		lbl := strings.TrimSpace(*label)
		if lbl == "" {
			if dec.TargetHint != "" {
				lbl = dec.TargetHint
			} else {
				lbl = dec.Summary
			}
		}

		cfg := config.Load()
		item := config.WarmupItem{
			ID:      shortRandomID(),
			Label:   lbl,
			Args:    opArgs,
			Enabled: true,
		}
		cfg.WarmupItems = append(cfg.WarmupItems, item)
		if err := config.Save(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "save config failed: %v\n", err)
			return 1
		}
		_, _ = client.ReloadConfig()
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(item)
		return 0

	case "remove", "rm", "delete":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "usage: 1password-cli-cache warmup remove <id>")
			return 2
		}
		id := rest[0]
		cfg := config.Load()
		next := make([]config.WarmupItem, 0, len(cfg.WarmupItems))
		found := false
		for _, it := range cfg.WarmupItems {
			if it.ID == id {
				found = true
				continue
			}
			next = append(next, it)
		}
		if !found {
			fmt.Fprintf(os.Stderr, "warmup item %q not found\n", id)
			return 1
		}
		cfg.WarmupItems = next
		if err := config.Save(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "save config failed: %v\n", err)
			return 1
		}
		_, _ = client.ReloadConfig()
		fmt.Printf("Removed warmup item %s\n", id)
		return 0

	case "toggle":
		if len(rest) < 2 {
			fmt.Fprintln(os.Stderr, "usage: 1password-cli-cache warmup toggle <id> <true|false>")
			return 2
		}
		id := rest[0]
		val, err := strconv.ParseBool(rest[1])
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid boolean %q\n", rest[1])
			return 2
		}
		cfg := config.Load()
		found := false
		for i := range cfg.WarmupItems {
			if cfg.WarmupItems[i].ID == id {
				cfg.WarmupItems[i].Enabled = val
				found = true
				break
			}
		}
		if !found {
			fmt.Fprintf(os.Stderr, "warmup item %q not found\n", id)
			return 1
		}
		if err := config.Save(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "save config failed: %v\n", err)
			return 1
		}
		_, _ = client.ReloadConfig()
		fmt.Printf("Updated warmup item %s enabled=%v\n", id, val)
		return 0

	case "run":
		fs := flag.NewFlagSet("warmup run", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "output JSON summary")
		ttlOverride := fs.String("ttl", "", "optional TTL override for this warmup batch")
		if err := fs.Parse(rest); err != nil {
			return 2
		}
		return executeWarmupBatch(client, *asJSON, *ttlOverride)

	default:
		fmt.Fprintf(os.Stderr, "unknown warmup subcommand: %s\n", sub)
		return 2
	}
}

// executeWarmupBatch runs all enabled warmup items sequentially inside a SINGLE shared PTY
// (via macOS `/usr/bin/script -q /dev/null`) so 1Password CLI shares one controlling TTY session
// and prompts Touch ID only once for the whole batch.
func executeWarmupBatch(client *cache.Client, asJSON bool, ttlOverride string) int {
	cfg := config.Load()
	if !cfg.Enabled {
		fmt.Fprintln(os.Stderr, "cache is currently disabled; enable it before running warmup")
		return 1
	}

	var active []config.WarmupItem
	for _, it := range cfg.WarmupItems {
		if it.Enabled && len(it.Args) > 0 {
			active = append(active, it)
		}
	}

	res := warmupRunResult{
		Total:   len(active),
		Results: make([]warmupItemResult, 0, len(active)),
	}
	if len(active) == 0 {
		if asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(res)
		} else {
			fmt.Println("No enabled warmup items configured.")
		}
		return 0
	}

	if err := client.EnsureRunning(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to start daemon: %v\n", err)
		return 1
	}

	// Locate the wrapper `op` binary adjacent to ourselves.
	self, _ := os.Executable()
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	opWrapper := filepath.Join(filepath.Dir(self), "op")
	if _, err := os.Stat(opWrapper); err != nil {
		opWrapper = "op"
	}

	// Build a single shell script executed inside one shared PTY (`/usr/bin/script -q /dev/null`).
	// Secret stdout is discarded to /dev/null; only structured per-item exit markers are printed.
	var sb strings.Builder
	for _, it := range active {
		sb.WriteString(shellQuote(opWrapper))
		for _, a := range it.Args {
			sb.WriteByte(' ')
			sb.WriteString(shellQuote(a))
		}
		sb.WriteString(" >/dev/null 2>&1\n")
		sb.WriteString(fmt.Sprintf("printf 'WARMUP_RESULT:%s:%%d\\n' $?\n", it.ID))
	}

	env := os.Environ()
	if strings.TrimSpace(ttlOverride) != "" {
		env = append(env, "OP_CACHE_TTL="+strings.TrimSpace(ttlOverride))
	}

	rawOut, _ := ptyrun.RunInSharedPTY(sb.String(), env)

	exitMap := make(map[string]int, len(active))
	for _, line := range strings.Split(strings.ReplaceAll(rawOut, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "WARMUP_RESULT:") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) == 3 {
			if code, err := strconv.Atoi(parts[2]); err == nil {
				exitMap[parts[1]] = code
			}
		}
	}

	for _, it := range active {
		code, ok := exitMap[it.ID]
		if ok && code == 0 {
			res.Succeeded++
			res.Results = append(res.Results, warmupItemResult{ID: it.ID, Label: it.Label, OK: true})
		} else {
			res.Failed++
			errMsg := "未返回执行结果"
			if ok {
				errMsg = fmt.Sprintf("退出码 %d", code)
			}
			res.Results = append(res.Results, warmupItemResult{ID: it.ID, Label: it.Label, OK: false, Error: errMsg})
		}
	}

	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
	} else {
		fmt.Printf("Warmup complete: %d/%d succeeded\n", res.Succeeded, res.Total)
		for _, r := range res.Results {
			if r.OK {
				fmt.Printf("  [OK]   %s\n", r.Label)
			} else {
				fmt.Printf("  [FAIL] %s (%s)\n", r.Label, r.Error)
			}
		}
	}
	if res.Failed > 0 {
		return 1
	}
	return 0
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shortRandomID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "w-" + hex.EncodeToString(b[:])
}

func runConfig(client *cache.Client, args []string) int {
	if len(args) == 0 || args[0] == "show" {
		asJSON := false
		for _, a := range args {
			if a == "--json" {
				asJSON = true
			}
		}
		cfg := config.Load()
		if asJSON {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(cfg)
			return 0
		}
		fmt.Printf("Config path:      %s\n", config.Path())
		fmt.Printf("enabled:          %v\n", cfg.Enabled)
		fmt.Printf("ttl:              %s (%ds)\n", cfg.TTL(), cfg.TTLSeconds)
		fmt.Printf("list_ttl:         %s (%ds)\n", cfg.ListTTL(), cfg.ListTTLSeconds)
		fmt.Printf("inflight_timeout: %s (%ds)\n", cfg.InflightTimeout(), cfg.InflightTimeoutSeconds)
		fmt.Printf("max_entries:      %d\n", cfg.MaxEntries)
		fmt.Printf("max_entry_bytes:  %d\n", cfg.MaxEntryBytes)
		fmt.Printf("max_total_bytes:  %d\n", cfg.MaxTotalBytes)
		fmt.Printf("clear_on_lock:    %v\n", cfg.ClearOnScreenLock)
		fmt.Printf("preauth_scope:    %s\n", cfg.PreauthScope)
		fmt.Printf("preauth_ttl:      %s (%ds)\n", time.Duration(cfg.PreauthTTLSeconds)*time.Second, cfg.PreauthTTLSeconds)
		fmt.Printf("preauth_keep_lock:%v\n", cfg.PreauthKeepOnLock)
		fmt.Printf("ssh_agent_enabled:%v\n", cfg.SSHAgentEnabled)
		fmt.Printf("ssh_agent_mode:   %s\n", cfg.SSHAgentMode)
		fmt.Printf("analytics_enabled:%v\n", cfg.AnalyticsEnabled)
		fmt.Printf("analytics_days:   %d\n", cfg.AnalyticsRetentionDays)
		fmt.Printf("analytics_hints:  %v\n", cfg.AnalyticsRecordTargetHint)
		fmt.Printf("miss_policy:      %s\n", cfg.SnapshotMissPolicy)
		fmt.Printf("known_op_version: %s\n", cfg.KnownOpVersion)
		fmt.Printf("warmup_items:     %d\n", len(cfg.WarmupItems))
		return 0
	}

	if args[0] == "path" {
		fmt.Println(config.Path())
		return 0
	}

	if args[0] == "reset" {
		old := config.Load()
		cfg := config.Default()
		cfg.WarmupItems = old.WarmupItems // preserve user's warmup list on parameter reset
		if realBin, err := realop.Find(); err == nil {
			if realVer, err := realop.Version(realBin); err == nil {
				cfg.KnownOpVersion = realVer
			}
		}
		if err := config.Save(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "config reset failed: %v\n", err)
			return 1
		}
		_, _ = client.ReloadConfig()
		cache.RestoreSSHAgentDefaults(cache.SocketPath(), cfg)
		fmt.Printf("Reset config to defaults at %s\n", config.Path())
		return 0
	}

	if args[0] == "ack-op-version" {
		realBin, err := realop.Find()
		if err != nil {
			fmt.Fprintf(os.Stderr, "ack-op-version failed: %v\n", err)
			return 1
		}
		realVer, err := realop.Version(realBin)
		if err != nil || realVer == "" {
			fmt.Fprintf(os.Stderr, "failed to query official op version: %v\n", err)
			return 1
		}
		cfg := config.Load()
		cfg.KnownOpVersion = realVer
		if err := config.Save(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "save config failed: %v\n", err)
			return 1
		}
		_, _ = client.ReloadConfig()
		fmt.Printf("Acknowledged official op version %s\n", realVer)
		return 0
	}

	if args[0] == "set" {
		fs := flag.NewFlagSet("config set", flag.ContinueOnError)
		enabledStr := fs.String("enabled", "", "enable or disable caching (true/false)")
		ttlStr := fs.String("ttl", "", "unified cache TTL (e.g. 4h, 8h, 3d, 7d, or seconds)")
		listTTLStr := fs.String("list-ttl", "", "list/whoami cache TTL (e.g. 60s, 2m, or seconds)")
		inflightStr := fs.String("inflight", "", "single-flight wait timeout (e.g. 180s, 3m, or seconds)")
		maxEntries := fs.Int("max-entries", -1, "maximum cached entries (16..4096)")
		maxEntryBytes := fs.Int("max-entry-bytes", -1, "maximum entry size in bytes")
		clearOnLockStr := fs.String("clear-on-lock", "", "clear cache on macOS screen lock/sleep (true/false)")
		preauthScopeStr := fs.String("preauth-scope", "", "default preauth scope (work/dev/all)")
		preauthTTLStr := fs.String("preauth-ttl", "", "default cache duration (e.g. 4h, 8h, 3d, 7d)")
		preauthKeepStr := fs.String("preauth-keep-on-lock", "", "default preauth keep-on-lock (true/false)")
		sshAgentStr := fs.String("ssh-agent", "", "enable or disable integrated SSH Agent cache proxy (true/false)")
		sshAgentModeStr := fs.String("ssh-agent-mode", "", "SSH routing mode: match (OpenSSH Match exec) or direct (Host *, compatible with tssh)")
		analyticsStr := fs.String("analytics", "", "enable or disable local SQLite usage analytics (true/false)")
		analyticsRetentionDays := fs.Int("analytics-retention-days", -1, "detailed event retention in days (0 = forever, or 7..3650)")
		analyticsHintsStr := fs.String("analytics-record-target-hint", "", "record non-sensitive item title / SSH host hint in analytics events (true/false)")
		snapshotMissPolicyStr := fs.String("snapshot-miss-policy", "", "snapshot miss shield policy: agents (default), strict, or passthrough")

		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}

		cfg := config.Load()
		justDisabled := false
		sshAgentToggled := false
		sshAgentModeChanged := false
		sshAgentWant := cfg.SSHAgentEnabled
		if *enabledStr != "" {
			v, err := strconv.ParseBool(*enabledStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --enabled value %q: %v\n", *enabledStr, err)
				return 2
			}
			if cfg.Enabled && !v {
				justDisabled = true
			}
			cfg.Enabled = v
		}
		if *ttlStr != "" {
			secs, err := config.ParseDurationSeconds(*ttlStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --ttl: %v\n", err)
				return 2
			}
			cfg.TTLSeconds = secs
			if *preauthTTLStr == "" {
				cfg.PreauthTTLSeconds = secs
			}
		}
		if *listTTLStr != "" {
			secs, err := config.ParseDurationSeconds(*listTTLStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --list-ttl: %v\n", err)
				return 2
			}
			cfg.ListTTLSeconds = secs
		}
		if *inflightStr != "" {
			secs, err := config.ParseDurationSeconds(*inflightStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --inflight: %v\n", err)
				return 2
			}
			cfg.InflightTimeoutSeconds = secs
		}
		if *maxEntries >= 0 {
			cfg.MaxEntries = *maxEntries
		}
		if *maxEntryBytes >= 0 {
			cfg.MaxEntryBytes = *maxEntryBytes
		}
		if *clearOnLockStr != "" {
			v, err := strconv.ParseBool(*clearOnLockStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --clear-on-lock value %q: %v\n", *clearOnLockStr, err)
				return 2
			}
			cfg.ClearOnScreenLock = v
		}
		if *preauthScopeStr != "" {
			s := strings.ToLower(strings.TrimSpace(*preauthScopeStr))
			if s != "work" && s != "dev" && s != "all" {
				fmt.Fprintf(os.Stderr, "invalid --preauth-scope %q (use work, dev, or all)\n", *preauthScopeStr)
				return 2
			}
			cfg.PreauthScope = s
		}
		if *preauthTTLStr != "" {
			secs, err := config.ParseDurationSeconds(*preauthTTLStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --preauth-ttl: %v\n", err)
				return 2
			}
			cfg.PreauthTTLSeconds = secs
			if *ttlStr == "" {
				cfg.TTLSeconds = secs
			}
		}
		if *preauthKeepStr != "" {
			v, err := strconv.ParseBool(*preauthKeepStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --preauth-keep-on-lock %q: %v\n", *preauthKeepStr, err)
				return 2
			}
			cfg.PreauthKeepOnLock = v
		}
		if *sshAgentModeStr != "" {
			m := strings.ToLower(strings.TrimSpace(*sshAgentModeStr))
			if m != sshagent.ModeMatch && m != sshagent.ModeDirect {
				fmt.Fprintf(os.Stderr, "invalid --ssh-agent-mode %q (use match or direct)\n", *sshAgentModeStr)
				return 2
			}
			cfg.SSHAgentMode = m
			sshAgentModeChanged = true
		}
		if *sshAgentStr != "" {
			v, err := strconv.ParseBool(*sshAgentStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --ssh-agent %q: %v\n", *sshAgentStr, err)
				return 2
			}
			cfg.SSHAgentEnabled = v
			sshAgentToggled = true
			sshAgentWant = v
			if v && strings.TrimSpace(cfg.SSHAgentUpstream) == "" {
				sockPath := cache.SocketPath()
				if cfgPath := cache.EffectiveSSHConfigPathForSocket(sockPath); cfgPath != "" {
					if peeked := sshagent.PeekUpstreamFromSSHConfig(cfgPath, sshagent.ProxySocketPath(sockPath)); peeked != "" {
						cfg.SSHAgentUpstream = peeked
					}
				}
				if strings.TrimSpace(cfg.SSHAgentUpstream) == "" {
					cfg.SSHAgentUpstream = sshagent.DefaultUpstreamSocket()
				}
			}
		}
		if *analyticsStr != "" {
			v, err := strconv.ParseBool(*analyticsStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --analytics %q: %v\n", *analyticsStr, err)
				return 2
			}
			cfg.AnalyticsEnabled = v
		}
		analyticsRetentionSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "analytics-retention-days" {
				analyticsRetentionSet = true
			}
		})
		if analyticsRetentionSet {
			cfg.AnalyticsRetentionDays = *analyticsRetentionDays
		}
		if *analyticsHintsStr != "" {
			v, err := strconv.ParseBool(*analyticsHintsStr)
			if err != nil {
				fmt.Fprintf(os.Stderr, "invalid --analytics-record-target-hint %q: %v\n", *analyticsHintsStr, err)
				return 2
			}
			cfg.AnalyticsRecordTargetHint = v
		}
		if *snapshotMissPolicyStr != "" {
			p := strings.ToLower(strings.TrimSpace(*snapshotMissPolicyStr))
			if p != config.SnapshotMissPolicyAgents && p != config.SnapshotMissPolicyStrict && p != config.SnapshotMissPolicyPassthrough {
				fmt.Fprintf(os.Stderr, "invalid --snapshot-miss-policy %q (use agents, strict, or passthrough)\n", *snapshotMissPolicyStr)
				return 2
			}
			cfg.SnapshotMissPolicy = p
		}

		if err := config.Save(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "save config failed: %v\n", err)
			return 1
		}
		if justDisabled {
			_, _ = client.ClearWithReason("暂停缓存自动清空")
		}
		if (sshAgentToggled && sshAgentWant) || (sshAgentModeChanged && cfg.SSHAgentEnabled) {
			if err := client.EnsureRunning(); err != nil {
				cache.RestoreSSHAgentDefaults(cache.SocketPath(), cfg)
				fmt.Fprintf(os.Stderr, "failed to start daemon for ssh-agent: %v\n", err)
				return 1
			}
		}
		_, _ = client.ReloadConfig()
		if sshAgentToggled && !sshAgentWant {
			cache.RestoreSSHAgentDefaults(cache.SocketPath(), cfg)
		}

		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(cfg)
		return 0
	}

	fmt.Fprintf(os.Stderr, "unknown config subcommand: %s\n", args[0])
	return 2
}

func runDoctor(client *cache.Client, sock string) int {
	fmt.Printf("1password-cli-cache doctor (v%s)\n", version)
	fmt.Println("----------------------------------------")

	opCandidates := allOpInPATH()
	if len(opCandidates) == 0 {
		fmt.Printf("[FAIL] 'op' not found in PATH\n")
	} else {
		firstOp := opCandidates[0]
		if realop.IsCacheWrapper(firstOp) {
			fmt.Printf("[OK]   PATH resolves 'op' -> %s (wrapper active)\n", firstOp)
		} else {
			fmt.Printf("[WARN] PATH resolves 'op' -> %s (NOT cache wrapper!)\n", firstOp)
			fmt.Printf("       PATH order for 'op': %s\n", strings.Join(opCandidates, " -> "))
			fmt.Printf("       Fix: run '1password-cli-cache shim install --shell' and restart your shell (or 'exec $SHELL')\n")
		}
	}

	realBin, err := realop.Find()
	if err != nil {
		fmt.Printf("[FAIL] Official op not found: %v\n", err)
		fmt.Printf("       Fix: brew install --cask 1password-cli\n")
	} else {
		realVer, _ := realop.Version(realBin)
		fmt.Printf("[OK]   Official op -> %s (resolved: %s, version: %s)\n", realBin, realop.ResolvedPath(realBin), realVer)
	}

	readiness := opready.Check()
	switch readiness.Code {
	case opready.CodeReady:
		switch readiness.AuthMode {
		case "desktop_app":
			if readiness.SettingsUnreadable {
				fmt.Printf("[OK]   1Password Desktop App running (settings.json blocked by macOS TCC; auto-setting OP_BIOMETRIC_UNLOCK_ENABLED=true)\n")
			} else {
				fmt.Printf("[OK]   1Password Desktop App running & CLI integration enabled\n")
			}
		default:
			fmt.Printf("[OK]   1Password auth ready (mode=%s)\n", readiness.AuthMode)
		}
	case opready.CodeOpMissing:
		if !readiness.AppInstalled {
			fmt.Printf("[WARN] 1Password Desktop App not found (install via 'brew install --cask 1password' or 1password.com)\n")
		}
	case opready.CodeAppMissing:
		fmt.Printf("[FAIL] 1Password Desktop App not installed (and no standalone CLI account / service token)\n")
		fmt.Printf("       Fix: %s\n", readiness.ActionHint)
	case opready.CodeAppNotSetup:
		fmt.Printf("[WARN] 1Password Desktop App installed (%s) but not yet initialized/signed in\n", readiness.AppPath)
		fmt.Printf("       Fix: %s\n", readiness.ActionHint)
	case opready.CodeCLIIntegrationDisabled:
		fmt.Printf("[WARN] 1Password Desktop CLI integration is disabled\n")
		fmt.Printf("       Fix: %s\n", readiness.ActionHint)
	case opready.CodeAppNotRunning:
		fmt.Printf("[WARN] 1Password Desktop App is not running (CLI integration enabled)\n")
		fmt.Printf("       Fix: %s\n", readiness.ActionHint)
	}

	fmt.Printf("[INFO] Socket path (%d bytes): %s\n", len(sock), sock)
	if len(sock) >= 100 {
		fmt.Printf("[WARN] Socket path is close to macOS 104-byte sun_path limit!\n")
	}
	if stats, err := client.Status(); err != nil {
		fmt.Printf("[INFO] Daemon: stopped (will auto-start lazily on first cached read)\n")
	} else {
		if stats.DaemonVersion != version {
			fmt.Printf("[WARN] Daemon running v%s != CLI v%s (run '1password-cli-cache restart')\n", stats.DaemonVersion, version)
		} else {
			fmt.Printf("[OK]   Daemon running v%s (pid=%d, entries=%d/%d, bytes=%d)\n",
				stats.DaemonVersion, stats.PID, stats.Entries, stats.Config.MaxEntries, stats.TotalBytes)
		}
	}

	appPath := "/Applications/1Password CLI Cache.app"
	if _, err := os.Stat(appPath); err == nil {
		out, _ := exec.Command("pgrep", "-x", "1PasswordCLICache").Output()
		if len(strings.TrimSpace(string(out))) > 0 {
			fmt.Printf("[OK]   macOS App installed & running (screen-lock auto-clear active)\n")
		} else {
			fmt.Printf("[WARN] macOS App installed at %s but NOT running (screen-lock auto-clear inactive)\n", appPath)
		}
	} else {
		fmt.Printf("[INFO] macOS App not installed at %s\n", appPath)
	}

	cfg := config.Load()
	proxySock := sshagent.ProxySocketPath(sock)
	sshCfgPath := cache.EffectiveSSHConfigPathForSocket(sock)
	sshClient := sshagent.DetectSSHClient()
	if sshClient.Path != "" {
		if sshClient.Kind == "openssh" {
			fmt.Printf("[OK]   PATH resolves 'ssh' -> %s (OpenSSH)\n", sshClient.Path)
		} else if cfg.SSHAgentEnabled && cfg.SSHAgentMode == sshagent.ModeDirect {
			fmt.Printf("[OK]   PATH resolves 'ssh' -> %s (resolved: %s, client: %s; compatible with direct Host * mode)\n",
				sshClient.Path, sshClient.ResolvedPath, sshClient.Kind)
		} else if cfg.SSHAgentEnabled {
			fmt.Printf("[WARN] PATH resolves 'ssh' -> %s (resolved: %s, client: %s) — NOT OpenSSH!\n",
				sshClient.Path, sshClient.ResolvedPath, sshClient.Kind)
			fmt.Printf("       Non-OpenSSH clients (e.g. tssh) skip 'Match exec' in ~/.ssh/config and bypass the SSH cache!\n")
			fmt.Printf("       Fix A (for ssh/tssh/git/AI agents): 1password-cli-cache ssh-agent enable --mode=direct\n")
			fmt.Printf("       Fix B (for git only):               git config --global core.sshCommand /usr/bin/ssh\n")
		} else {
			fmt.Printf("[INFO] PATH resolves 'ssh' -> %s (resolved: %s, client: %s; use --mode=direct if enabling SSH cache)\n",
				sshClient.Path, sshClient.ResolvedPath, sshClient.Kind)
		}
	}
	if sshClient.GitSSHCommand != "" {
		fmt.Printf("[INFO] git core.sshCommand -> %s\n", sshClient.GitSSHCommand)
	} else if sshClient.Kind != "" && sshClient.Kind != "openssh" {
		fmt.Printf("[INFO] git core.sshCommand is unset (git uses PATH 'ssh' -> %s)\n", sshClient.Path)
	}

	if cfg.SSHAgentEnabled {
		cfgMode := sshagent.SSHConfigMode(sshCfgPath)
		managed := cfgMode != ""
		if stats, err := client.Status(); err == nil && stats.SSHAgentActive {
			if managed {
				fmt.Printf("[OK]   SSH Agent proxy active (%d cached key(s), mode=%s, socket: %s, ssh_config managed=%v)\n",
					stats.SSHAgentKeys, cfg.SSHAgentMode, proxySock, managed)
			} else {
				fmt.Printf("[WARN] SSH Agent proxy active (%d cached key(s)), but ~/.ssh/config rule is missing (managed=false)!\n",
					stats.SSHAgentKeys)
				fmt.Printf("       Fix: run '1password-cli-cache ssh-agent enable --mode=%s'\n", cfg.SSHAgentMode)
			}
		} else {
			fmt.Printf("[WARN] SSH Agent enabled in config (mode=%s) but proxy not active (socket: %s, ssh_config managed=%v)\n",
				cfg.SSHAgentMode, proxySock, managed)
		}
		if idAgent := sshagent.ProbeOpenSSHIdentityAgent("github.com"); idAgent != "" {
			fmt.Printf("[INFO] Live '/usr/bin/ssh -G github.com' -> identityagent %s\n", idAgent)
		}
	} else {
		fmt.Printf("[INFO] SSH Agent proxy disabled (enable via App Settings or '1password-cli-cache ssh-agent enable')\n")
	}

	fmt.Println("[NOTE] Passthrough commands (not cached): op run, op inject, op document get, op plugin run, --otp")

	// Live multi-shell PATH probes in clean environments to verify real-world resolution
	// across non-interactive scripts (zsh -c), login shells after path_helper (zsh -lc),
	// and bash login shells (bash -lc) when applicable.
	if home, herr := config.UserHomeDir(); herr == nil && home != "" {
		probeShellOpResolution(home)
	}
	return 0
}

const (
	shimShellMarker       = "# Added by 1password-cli-cache"
	shimZshHookLine       = `if [ -r "$HOME/.local/share/1password-cli-cache/env.zsh" ]; then . "$HOME/.local/share/1password-cli-cache/env.zsh"; fi`
	shimShHookLine        = `if [ -r "$HOME/.local/share/1password-cli-cache/env.sh" ]; then . "$HOME/.local/share/1password-cli-cache/env.sh"; fi`
	legacyZshDedupLine    = `path=("$HOME/.local/share/1password-cli-cache/bin" ${path:#"$HOME/.local/share/1password-cli-cache/bin"}); export PATH`
	legacyBashDedupLine   = `_op_d="$HOME/.local/share/1password-cli-cache/bin"; PATH=":$PATH:"; PATH="$_op_d${PATH//":$_op_d:"/:}"; PATH="${PATH%:}"; export PATH; unset _op_d`
	legacyDedicatedPathLn = `export PATH="$HOME/.local/share/1password-cli-cache/bin:$PATH"`
	legacyShimShellPathLn = `export PATH="$HOME/.local/bin:$PATH"`

	envZshScript = `# 1password-cli-cache shell env (managed automatically; do not edit)
() {
  emulate -L zsh
  local d="$HOME/.local/share/1password-cli-cache/bin"
  [ -d "$d" ] || return 0
  path=("$d" ${path:#"$d"})
  export PATH
}
`
	envShScript = `# 1password-cli-cache shell env (managed automatically; do not edit)
_op_cache_d="$HOME/.local/share/1password-cli-cache/bin"
if [ -d "$_op_cache_d" ]; then
  _op_cache_p=":${PATH-}:"
  while case "$_op_cache_p" in *":$_op_cache_d:"*) true;; *) false;; esac; do
    _op_cache_p="${_op_cache_p%%":$_op_cache_d:"*}:${_op_cache_p#*":$_op_cache_d:"}"
  done
  _op_cache_p="${_op_cache_p#:}"
  _op_cache_p="${_op_cache_p%:}"
  PATH="$_op_cache_d${_op_cache_p:+:$_op_cache_p}"
  export PATH
  unset _op_cache_p
fi
unset _op_cache_d
`
)

func isManagedShimPathLine(line string) bool {
	t := strings.TrimSpace(line)
	switch t {
	case shimZshHookLine,
		shimShHookLine,
		legacyZshDedupLine,
		legacyBashDedupLine,
		legacyDedicatedPathLn,
		legacyShimShellPathLn:
		return true
	}
	return strings.Contains(t, ".local/share/1password-cli-cache/env.")
}

func shimPathLineForRC(rcPath string) string {
	base := filepath.Base(rcPath)
	if strings.HasPrefix(base, ".zsh") || strings.HasPrefix(base, ".zprofile") {
		return shimZshHookLine
	}
	return shimShHookLine
}

func managedDataDir(home string) string {
	return filepath.Join(home, ".local", "share", "1password-cli-cache")
}

func dedicatedShimDir(home string) string {
	return filepath.Join(managedDataDir(home), "bin")
}

func legacyShimDir(home string) string {
	return filepath.Join(home, ".local", "bin")
}

func installManagedEnvFiles(home string) error {
	dir := managedDataDir(home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "env.zsh"), []byte(envZshScript), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "env.sh"), []byte(envShScript), 0o644); err != nil {
		return err
	}
	return nil
}

func removeManagedEnvFilesAndEmptyDirs(home string) {
	dir := managedDataDir(home)
	_ = os.Remove(filepath.Join(dir, "env.zsh"))
	_ = os.Remove(filepath.Join(dir, "env.sh"))
	_ = os.Remove(filepath.Join(dir, ".DS_Store"))
	_ = os.Remove(filepath.Join(dir, "bin", ".DS_Store"))
	_ = os.Remove(filepath.Join(dir, "bin"))
	_ = os.Remove(dir)
}

func detectLoginShellName(home string) string {
	if envSh := strings.TrimSpace(os.Getenv("SHELL")); envSh != "" {
		return filepath.Base(envSh)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "dscl", ".", "-read", home, "UserShell").Output()
	if err == nil {
		fields := strings.Fields(string(out))
		if len(fields) >= 2 {
			return filepath.Base(fields[len(fields)-1])
		}
	}
	return "zsh"
}

func probeShellOpResolution(home string) {
	user := os.Getenv("USER")
	if user == "" {
		user = filepath.Base(home)
	}
	baseEnv := []string{
		"HOME=" + home,
		"USER=" + user,
		"LOGNAME=" + user,
		"PATH=/usr/bin:/bin",
	}
	if zdot := strings.TrimSpace(os.Getenv("ZDOTDIR")); zdot != "" {
		baseEnv = append(baseEnv, "ZDOTDIR="+zdot)
	}

	type shellProbe struct {
		label string
		bin   string
		args  []string
		env   []string
	}
	probes := []shellProbe{
		{
			label: "zsh -c (scripts / AI agents)",
			bin:   "/bin/zsh",
			args:  []string{"-c", "command -v op"},
			env:   append(append([]string(nil), baseEnv...), "SHELL=/bin/zsh"),
		},
		{
			label: "zsh -lc (login / Terminal / IDE)",
			bin:   "/bin/zsh",
			args:  []string{"-lc", "command -v op"},
			env:   append(append([]string(nil), baseEnv...), "SHELL=/bin/zsh"),
		},
	}

	hasBashRC := detectLoginShellName(home) == "bash"
	if !hasBashRC {
		for _, name := range []string{".bash_profile", ".bash_login", ".profile", ".bashrc"} {
			if _, err := os.Lstat(filepath.Join(home, name)); err == nil {
				hasBashRC = true
				break
			}
		}
	}
	if hasBashRC {
		probes = append(probes, shellProbe{
			label: "bash -lc (bash login shell)",
			bin:   "/bin/bash",
			args:  []string{"-lc", "command -v op"},
			env:   append(append([]string(nil), baseEnv...), "SHELL=/bin/bash"),
		})
	}

	for _, p := range probes {
		if _, err := os.Stat(p.bin); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cmd := exec.CommandContext(ctx, p.bin, p.args...)
		cmd.Env = p.env
		out, err := cmd.Output()
		cancel()
		resolved := strings.TrimSpace(string(out))
		if err == nil && resolved != "" && realop.IsCacheWrapper(resolved) {
			fmt.Printf("[OK]   Probe %-32s -> %s\n", p.label, resolved)
		} else if resolved != "" {
			fmt.Printf("[WARN] Probe %-32s -> %s (bypasses cache!)\n", p.label, resolved)
		} else {
			fmt.Printf("[WARN] Probe %-32s -> 'op' not resolved in clean shell\n", p.label)
		}
	}
}

func allOpInPATH() []string {
	var out []string
	seen := make(map[string]struct{})
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, "op")
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			if _, dup := seen[cand]; !dup {
				seen[cand] = struct{}{}
				out = append(out, cand)
			}
		}
	}
	return out
}

func detectOpPathConflict() string {
	cands := allOpInPATH()
	if len(cands) == 0 {
		return ""
	}
	if !realop.IsCacheWrapper(cands[0]) {
		return cands[0]
	}
	return ""
}

func installSymlinkAt(shimPath, target string) error {
	if err := os.MkdirAll(filepath.Dir(shimPath), 0o755); err != nil {
		return err
	}
	if fi, err := os.Lstat(shimPath); err == nil {
		if fi.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("refusing to overwrite non-symlink file at %s", shimPath)
		}
		_ = os.Remove(shimPath)
	}
	return os.Symlink(target, shimPath)
}

func removeSymlinkIfOurs(shimPath string) (bool, error) {
	fi, err := os.Lstat(shimPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return false, fmt.Errorf("refusing to remove non-symlink %s", shimPath)
	}
	dest, _ := os.Readlink(shimPath)
	if !strings.Contains(filepath.Base(dest), "1password-cli-cache") {
		return false, fmt.Errorf("refusing to remove %s (points to %s, not 1password-cli-cache)", shimPath, dest)
	}
	if err := os.Remove(shimPath); err != nil {
		return false, err
	}
	return true, nil
}

func runShim(client *cache.Client, sock string, args []string) int {
	sub := "status"
	withShell := false
	for _, a := range args {
		switch a {
		case "--shell":
			withShell = true
		default:
			if sub == "status" && !strings.HasPrefix(a, "-") {
				sub = a
			}
		}
	}
	home, err := config.UserHomeDir()
	if err != nil || home == "" {
		fmt.Fprintf(os.Stderr, "cannot resolve home directory: %v\n", err)
		return 1
	}
	primaryShimDir := dedicatedShimDir(home)
	primaryShimPath := filepath.Join(primaryShimDir, "op")
	compatShimPath := filepath.Join(legacyShimDir(home), "op")

	switch sub {
	case "install":
		target := resolveStableSelfPath(home)
		if err := installSymlinkAt(primaryShimPath, target); err != nil {
			fmt.Fprintf(os.Stderr, "failed to install shim %s: %v\n", primaryShimPath, err)
			return 1
		}
		fmt.Printf("Installed dedicated op shim: %s -> %s\n", primaryShimPath, target)

		if err := installManagedEnvFiles(home); err != nil {
			fmt.Fprintf(os.Stderr, "failed to write shell env scripts under %s: %v\n", managedDataDir(home), err)
			return 1
		}

		// Clean up any legacy ~/.local/bin/op symlink from older versions.
		if removed, _ := removeSymlinkIfOurs(compatShimPath); removed {
			fmt.Printf("Removed legacy op shim:     %s\n", compatShimPath)
		}

		// If daemon is already running an older version, restart cleanly so version matches.
		if st, err := client.Status(); err == nil && st.DaemonVersion != version {
			_ = client.Shutdown()
			client.WaitStopped(3 * time.Second)
			_ = client.EnsureRunning()
		}

		if withShell {
			if noRC := strings.ToLower(strings.TrimSpace(os.Getenv("OP_CACHE_NO_SHELL_RC"))); noRC == "1" || noRC == "true" || noRC == "yes" {
				fmt.Printf("[INFO] OP_CACHE_NO_SHELL_RC is set; skipped shell startup file edits.\n")
				fmt.Printf("       Add to zsh rc:  %s\n", shimZshHookLine)
				fmt.Printf("       Add to bash rc: %s\n", shimShHookLine)
				return 0
			}
			// Clean up stray empty-except-us files previously created by older versions
			// (e.g. ~/.bash_profile shadowing ~/.profile, or an otherwise empty ~/.zshrc).
			cleanupStrayCreatedRCFiles(home)

			hadErr := false
			for _, rcPath := range shellRCPathsForInstall(home) {
				updated, rerr := ensureShellPath(rcPath)
				if rerr != nil {
					hadErr = true
					fmt.Fprintf(os.Stderr, "[WARN] could not update %s: %v\n", rcPath, rerr)
				} else if updated {
					fmt.Printf("[OK]   Configured env hook in %s\n", rcPath)
				} else {
					fmt.Printf("[OK]   Env hook already active in %s\n", rcPath)
				}
			}
			if hadErr {
				return 1
			}
			return 0
		}

		// Verify PATH precedence.
		resolvedOp, _ := exec.LookPath("op")
		if !realop.IsCacheWrapper(resolvedOp) {
			fmt.Printf("\n[NOTE] Your PATH currently resolves 'op' to %q instead of %s.\n", resolvedOp, primaryShimPath)
			fmt.Println("Run the command below to place the dedicated shim directory at the front of PATH:")
			fmt.Println(`  1password-cli-cache shim install --shell`)
		} else {
			fmt.Println("[OK]   PATH resolves 'op' to the cache shim.")
		}
		return 0

	case "uninstall":
		_ = client.Shutdown()
		if withShell {
			for _, rcPath := range shellRCPathsForUninstall(home) {
				if removed, deletedFile, rerr := removeShellPath(rcPath); rerr == nil && removed {
					if deletedFile {
						fmt.Printf("Removed empty rc file %s (contained only 1password-cli-cache hook).\n", rcPath)
					} else {
						fmt.Printf("Removed 1password-cli-cache hook from %s.\n", rcPath)
					}
				}
			}
		}
		removedAny := false
		for _, p := range []string{primaryShimPath, compatShimPath} {
			removed, rerr := removeSymlinkIfOurs(p)
			if rerr != nil {
				fmt.Fprintf(os.Stderr, "[WARN] %v\n", rerr)
			} else if removed {
				removedAny = true
				fmt.Printf("Removed op shim %s.\n", p)
			}
		}
		removeManagedEnvFilesAndEmptyDirs(home)
		if !removedAny {
			fmt.Printf("No op shim found at %s or %s.\n", primaryShimPath, compatShimPath)
		}
		return 0

	case "status":
		if dest, err := os.Readlink(primaryShimPath); err == nil {
			fmt.Printf("Dedicated shim: %s -> %s\n", primaryShimPath, dest)
		} else {
			fmt.Printf("Dedicated shim: not installed (%s)\n", primaryShimPath)
		}
		cands := allOpInPATH()
		if len(cands) > 0 {
			fmt.Printf("PATH op order:  %s\n", strings.Join(cands, " -> "))
		} else {
			fmt.Println("PATH op order:  not found")
		}
		return 0

	default:
		fmt.Fprintln(os.Stderr, "usage: 1password-cli-cache shim [install|uninstall|status] [--shell]")
		return 2
	}
}

func parseZDotDirFromZshenv(home string) string {
	raw, err := os.ReadFile(filepath.Join(home, ".zshenv"))
	if err != nil {
		return ""
	}
	var found string
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		t = strings.TrimPrefix(t, "export ")
		t = strings.TrimSpace(t)
		if !strings.HasPrefix(t, "ZDOTDIR=") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(t, "ZDOTDIR="))
		if idx := strings.Index(val, " #"); idx >= 0 {
			val = strings.TrimSpace(val[:idx])
		}
		val = strings.Trim(val, `"'`)
		val = strings.ReplaceAll(val, "${HOME}", home)
		val = strings.ReplaceAll(val, "$HOME", home)
		if strings.HasPrefix(val, "~/") {
			val = filepath.Join(home, val[2:])
		}
		if val != "" {
			found = filepath.Clean(val)
		}
	}
	if found != "" {
		if fi, err := os.Stat(found); err == nil && fi.IsDir() {
			return found
		}
	}
	return ""
}

func zshDotDir(home string) string {
	if z := strings.TrimSpace(os.Getenv("ZDOTDIR")); z != "" {
		if fi, err := os.Stat(z); err == nil && fi.IsDir() {
			return filepath.Clean(z)
		}
	}
	if z := parseZDotDirFromZshenv(home); z != "" {
		return z
	}
	return home
}

func fileExistsNoFollow(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// isEmptyOrOnlyOurShellBlock returns true when rcPath is a regular (non-symlink) file
// that is either completely empty/whitespace-only (e.g. a 0-byte leftover left behind when
// an older v0.9.7/v0.9.8 uninstaller stripped our block during `brew upgrade`) or contains
// only our marker block.
func isEmptyOrOnlyOurShellBlock(rcPath string) bool {
	fi, err := os.Lstat(rcPath)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || fi.IsDir() {
		return false
	}
	raw, err := os.ReadFile(rcPath)
	if err != nil {
		return false
	}
	content := string(raw)
	if strings.TrimSpace(content) == "" {
		return true
	}
	cleaned, removed := stripShellPathBlocks(content)
	return removed && strings.TrimSpace(cleaned) == ""
}

// cleanupStrayCreatedRCFiles removes rc files that older versions created unnecessarily
// (including 0-byte files left after old v0.9.7/v0.9.8 `shim uninstall --shell` during upgrade).
func cleanupStrayCreatedRCFiles(home string) {
	sh := detectLoginShellName(home)
	zdir := zshDotDir(home)

	// Older versions created ~/.zshrc even when absent; only keep .zshrc if it has user content.
	for _, dir := range []string{zdir, home} {
		zshrc := filepath.Join(dir, ".zshrc")
		if isEmptyOrOnlyOurShellBlock(zshrc) {
			if err := os.Remove(zshrc); err == nil {
				fmt.Printf("Cleaned up stray %s (empty or contained only old 1password-cli-cache block).\n", zshrc)
			}
		}
	}

	// Older versions created ~/.bash_profile unconditionally for bash or prior runs, which shadows
	// an existing ~/.bash_login or ~/.profile. Remove it if empty or only our block AND either the
	// user isn't on bash or already has ~/.bash_login / ~/.profile.
	bashProfile := filepath.Join(home, ".bash_profile")
	if isEmptyOrOnlyOurShellBlock(bashProfile) {
		hasOtherLogin := fileExistsNoFollow(filepath.Join(home, ".bash_login")) || fileExistsNoFollow(filepath.Join(home, ".profile"))
		if sh != "bash" || hasOtherLogin {
			if err := os.Remove(bashProfile); err == nil {
				fmt.Printf("Cleaned up stray %s (empty or contained only old 1password-cli-cache block).\n", bashProfile)
			}
		}
	}

	// Similarly clean up an empty-or-ours-only ~/.bashrc for non-bash users.
	bashrc := filepath.Join(home, ".bashrc")
	if sh != "bash" && isEmptyOrOnlyOurShellBlock(bashrc) {
		if err := os.Remove(bashrc); err == nil {
			fmt.Printf("Cleaned up stray %s (empty or contained only old 1password-cli-cache block).\n", bashrc)
		}
	}
}

func shellRCPathsForInstall(home string) []string {
	sh := detectLoginShellName(home)
	zdir := zshDotDir(home)

	seen := make(map[string]struct{})
	var paths []string
	add := func(p string) {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			paths = append(paths, p)
		}
	}

	// Zsh startup files on macOS:
	// - ~/.zshenv: ALWAYS needed because non-interactive `zsh -c` without pre-set ZDOTDIR reads ~/.zshenv first.
	// - $ZDOTDIR/.zshenv (if ZDOTDIR != home and already exists): for shells started with ZDOTDIR in env.
	// - $ZDOTDIR/.zprofile: login shells (Terminal tabs, zsh -lc) after /etc/zprofile path_helper.
	// - $ZDOTDIR/.zshrc: ONLY when it already exists (in case it runs brew shellenv / mise / asdf).
	add(filepath.Join(home, ".zshenv"))
	if zdir != home && fileExistsNoFollow(filepath.Join(zdir, ".zshenv")) {
		add(filepath.Join(zdir, ".zshenv"))
	}
	add(filepath.Join(zdir, ".zprofile"))
	zshrc := filepath.Join(zdir, ".zshrc")
	if fileExistsNoFollow(zshrc) {
		add(zshrc)
	}

	// Bash / POSIX login file: pick the first existing file in bash's lookup order so we never
	// create ~/.bash_profile and shadow an existing ~/.bash_login or ~/.profile.
	bashLoginCandidates := []string{
		filepath.Join(home, ".bash_profile"),
		filepath.Join(home, ".bash_login"),
		filepath.Join(home, ".profile"),
	}
	foundBashLogin := ""
	for _, cand := range bashLoginCandidates {
		if fileExistsNoFollow(cand) {
			foundBashLogin = cand
			break
		}
	}
	if foundBashLogin != "" {
		add(foundBashLogin)
	} else if sh == "bash" {
		add(filepath.Join(home, ".bash_profile"))
	}

	bashrc := filepath.Join(home, ".bashrc")
	if sh == "bash" || fileExistsNoFollow(bashrc) {
		add(bashrc)
	}
	return paths
}

func shellRCPathsForUninstall(home string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(p string) {
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			out = append(out, p)
		}
	}
	zdir := zshDotDir(home)
	for _, dir := range []string{zdir, home} {
		add(filepath.Join(dir, ".zshenv"))
		add(filepath.Join(dir, ".zprofile"))
		add(filepath.Join(dir, ".zshrc"))
	}
	add(filepath.Join(home, ".bash_profile"))
	add(filepath.Join(home, ".bash_login"))
	add(filepath.Join(home, ".profile"))
	add(filepath.Join(home, ".bashrc"))
	return out
}

// lineMayMutatePATH detects lines after our hook that could push /opt/homebrew/bin or
// /usr/local/bin back ahead of our dedicated shim dir.
func lineMayMutatePATH(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || strings.HasPrefix(t, "#") {
		return false
	}
	lower := strings.ToLower(t)
	for _, pat := range []string{
		"path=",
		"path+=",
		"path=(",
		"brew shellenv",
		"path_helper",
		"/opt/homebrew",
		"/usr/local/bin",
		"mise activate",
		"asdf",
		"fnm env",
		"volta",
		"nix-daemon",
		".cargo/env",
	} {
		if strings.Contains(lower, pat) {
			return true
		}
	}
	return false
}

// hookAlreadyActiveAndSafe returns true if orig already contains the exact expected marker+hook
// block and no subsequent line mutates PATH, so we can avoid gratuitously rewriting the file.
func hookAlreadyActiveAndSafe(orig, hookLine string) bool {
	lines := strings.Split(orig, "\n")
	count := 0
	lastHookIdx := -1
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == shimShellMarker {
			if i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == hookLine {
				count++
				lastHookIdx = i + 1
				i++
				continue
			}
			// Found a legacy or malformed block — needs migration.
			return false
		}
	}
	if count != 1 || lastHookIdx < 0 {
		return false
	}
	for i := lastHookIdx + 1; i < len(lines); i++ {
		if lineMayMutatePATH(lines[i]) {
			return false
		}
	}
	return true
}

// ensureShellPath idempotently installs the fixed 1-line env hook in rcPath.
// - Never overwrites through a symlink (e.g. stow / nix home-manager dotfiles).
// - Preserves user placement when the hook is already active and nothing after it mutates PATH.
// - Migrates any legacy v0.9.6/v0.9.7/v0.9.8 block cleanly.
// - Uses os.WriteFile directly so it remains compatible with Homebrew 7.0 Seatbelt sandboxes.
func ensureShellPath(rcPath string) (bool, error) {
	hookLine := shimPathLineForRC(rcPath)
	if fi, lerr := os.Lstat(rcPath); lerr == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			if raw, rerr := os.ReadFile(rcPath); rerr == nil && hookAlreadyActiveAndSafe(string(raw), hookLine) {
				return false, nil
			}
			return false, fmt.Errorf("symlinked dotfile (skipped to avoid mutating external repo); add manually:\n       %s", hookLine)
		}
	}

	raw, err := os.ReadFile(rcPath)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	orig := string(raw)
	if hookAlreadyActiveAndSafe(orig, hookLine) {
		return false, nil
	}

	stripped, _ := stripShellPathBlocks(orig)

	var b strings.Builder
	b.WriteString(stripped)
	if len(stripped) > 0 && !strings.HasSuffix(stripped, "\n") {
		b.WriteByte('\n')
	}
	if len(stripped) > 0 {
		b.WriteByte('\n')
	}
	b.WriteString(shimShellMarker + "\n")
	b.WriteString(hookLine + "\n")
	desired := b.String()
	if desired == orig {
		return false, nil
	}

	mode := os.FileMode(0o644)
	if fi, serr := os.Stat(rcPath); serr == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.WriteFile(rcPath, []byte(desired), mode); err != nil {
		return false, err
	}
	return true, nil
}

func stripShellPathBlocks(content string) (string, bool) {
	if !strings.Contains(content, shimShellMarker) {
		return content, false
	}
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	removed := false
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == shimShellMarker {
			removed = true
			if i+1 < len(lines) && isManagedShimPathLine(lines[i+1]) {
				i++
			}
			// Drop one preceding blank separator line if we added one.
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, lines[i])
	}
	return strings.Join(out, "\n"), removed
}

// removeShellPath removes only the marked block(s) previously written by ensureShellPath.
// If stripping our block leaves a regular (non-symlink) rc file completely empty, it deletes
// the file so files created solely by 1password-cli-cache leave zero residue.
func removeShellPath(rcPath string) (removed bool, deletedFile bool, err error) {
	fi, lerr := os.Lstat(rcPath)
	if lerr != nil {
		if os.IsNotExist(lerr) {
			return false, false, nil
		}
		return false, false, lerr
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, false, nil
	}
	raw, err := os.ReadFile(rcPath)
	if err != nil {
		return false, false, err
	}
	cleaned, didRemove := stripShellPathBlocks(string(raw))
	if !didRemove {
		return false, false, nil
	}
	if strings.TrimSpace(cleaned) == "" {
		if rerr := os.Remove(rcPath); rerr == nil {
			return true, true, nil
		}
	}
	return true, false, os.WriteFile(rcPath, []byte(cleaned), fi.Mode().Perm())
}

// resolveStableSelfPath prefers a stable Homebrew/local launcher path over a versioned
// Cellar path so `brew upgrade` automatically upgrades the `~/.local/bin/op` shim target.
func resolveStableSelfPath(home string) string {
	selfAbs, _ := os.Executable()
	selfReal, _ := filepath.EvalSymlinks(selfAbs)

	candidates := []string{
		"/opt/homebrew/bin/1password-cli-cache",
		"/usr/local/bin/1password-cli-cache",
		filepath.Join(home, ".local", "bin", "1password-cli-cache"),
	}
	if p, err := exec.LookPath("1password-cli-cache"); err == nil {
		candidates = append([]string{p}, candidates...)
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if realC, err := filepath.EvalSymlinks(c); err == nil && selfReal != "" && realC == selfReal {
			return c
		}
	}
	if selfAbs != "" {
		return selfAbs
	}
	return "/opt/homebrew/bin/1password-cli-cache"
}

func runSSHAgentCmd(client *cache.Client, sock string, args []string) int {
	sub := "status"
	if len(args) > 0 {
		sub = strings.ToLower(strings.TrimSpace(args[0]))
	}
	switch sub {
	case "enable":
		setArgs := []string{"set", "--ssh-agent=true"}
		modeArg := ""
		for i := 1; i < len(args); i++ {
			a := strings.TrimSpace(args[i])
			if strings.HasPrefix(a, "--mode=") {
				modeArg = strings.TrimPrefix(a, "--mode=")
			} else if a == "--mode" && i+1 < len(args) {
				i++
				modeArg = strings.TrimSpace(args[i])
			}
		}
		if modeArg != "" {
			setArgs = append(setArgs, "--ssh-agent-mode="+modeArg)
		}
		code := runConfig(client, setArgs)
		if code == 0 {
			cfg := config.Load()
			if cfg.SSHAgentMode == sshagent.ModeMatch {
				if ci := sshagent.DetectSSHClient(); ci.Kind != "" && ci.Kind != "openssh" {
					fmt.Fprintf(os.Stderr, "[WARN] Detected non-OpenSSH client at %s (%s). It skips 'Match exec' — run '1password-cli-cache ssh-agent enable --mode=direct' for compatibility.\n", ci.Path, ci.Kind)
				}
			}
		}
		return code
	case "disable":
		return runConfig(client, []string{"set", "--ssh-agent=false"})
	case "mode":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: 1password-cli-cache ssh-agent mode <match|direct>")
			return 2
		}
		return runConfig(client, []string{"set", "--ssh-agent-mode=" + strings.TrimSpace(args[1])})
	case "restore":
		cfg := config.Load()
		ifStopped := false
		for _, a := range args[1:] {
			if a == "--if-stopped" {
				ifStopped = true
			}
		}
		if ifStopped {
			if cache.RestoreSSHAgentDefaultsIfStopped(sock, cfg) {
				fmt.Println("Restored default SSH Agent configuration and failover socket.")
			} else {
				fmt.Println("Daemon is currently running; skipped restore.")
			}
			return 0
		}
		cache.RestoreSSHAgentDefaults(sock, cfg)
		fmt.Println("Restored default SSH Agent configuration and failover socket.")
		return 0
	case "status":
		cfg := config.Load()
		stats, err := client.Status()
		proxySock := sshagent.ProxySocketPath(sock)
		upstream := cache.EffectiveSSHUpstream(cfg)
		active := err == nil && stats != nil && stats.SSHAgentActive
		keys := 0
		if err == nil && stats != nil {
			keys = stats.SSHAgentKeys
		}
		sshCfgPath := cache.EffectiveSSHConfigPathForSocket(sock)
		cfgMode := sshagent.SSHConfigMode(sshCfgPath)
		ci := sshagent.DetectSSHClient()
		fmt.Printf("Enabled:     %v\n", cfg.SSHAgentEnabled)
		fmt.Printf("Mode:        %s\n", cfg.SSHAgentMode)
		fmt.Printf("Active:      %v\n", active)
		fmt.Printf("Cached Keys: %d\n", keys)
		fmt.Printf("Proxy Sock:  %s\n", proxySock)
		fmt.Printf("Upstream:    %s\n", upstream)
		fmt.Printf("SSH Config:  managed=%v mode=%q (%s)\n", cfgMode != "", cfgMode, sshCfgPath)
		if ci.Path != "" {
			fmt.Printf("PATH ssh:    %s (kind=%s)\n", ci.Path, ci.Kind)
		}
		return 0
	default:
		fmt.Fprintln(os.Stderr, "usage: 1password-cli-cache ssh-agent [enable [--mode=match|direct]|disable|mode <match|direct>|restore|status]")
		return 2
	}
}

func runDaemon() {
	cfg := config.Load()
	d := cache.NewDaemonWithConfig(cache.SocketPath(), cfg)
	if err := d.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "1password-cli-cache daemon: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`1password-cli-cache — In-memory encrypted read-through cache for 1Password CLI (op)

Usage:
  1password-cli-cache preauth [--scope=work|dev|all] [--ttl=3d] [--vault=...] [--tags=...] [--keep-on-lock=true]
  1password-cli-cache catalog [--refresh]       List non-sensitive 1Password vault names & tags as JSON
  1password-cli-cache status [--json] [--fast]  Show status, stats, snapshot, chart buckets, and audit log
  1password-cli-cache stats [--days=30] [--json] Show persistent multi-day SQLite analytics (subcommands: export, path, reset)
  1password-cli-cache warmup [run|list|add|remove|toggle]  Pre-authorize explicit custom commands in one PTY
  1password-cli-cache delete <id>               Delete a single cached entry by ID
  1password-cli-cache clear                     Shred RAM key and clear all cached entries
  1password-cli-cache doctor                    Diagnose PATH, official op, daemon, and App status
  1password-cli-cache shim install|uninstall|status  Install/remove dedicated op PATH shim & env hooks (for Homebrew)
  1password-cli-cache ssh-agent [enable|disable|restore|status]  Manage integrated SSH Agent cache proxy
  1password-cli-cache config show|set|reset|ack-op-version
  1password-cli-cache start|stop|restart        Manage background daemon
  1password-cli-cache real                      Print resolved path to official op binary
  1password-cli-cache version                   Print version
`)
}

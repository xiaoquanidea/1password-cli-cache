package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/analytics"
	"github.com/xiaoquanidea/1password-cli-cache/internal/cache"
	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
)

func runStats(client *cache.Client, sock string, args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "path":
			return runStatsPath(sock)
		case "export":
			return runStatsExport(client, sock, args[1:])
		case "reset":
			return runStatsReset(client, sock, args[1:])
		case "help", "-h", "--help":
			printStatsUsage()
			return 0
		}
	}

	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	days := fs.Int("days", 30, "number of days to include (0 = all time)")
	asJSON := fs.Bool("json", false, "output analytics report as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unknown stats subcommand: %s\n\n", fs.Arg(0))
		printStatsUsage()
		return 2
	}
	if *days < 0 {
		fmt.Fprintln(os.Stderr, "--days must be >= 0")
		return 2
	}

	cfg := config.Load()
	rep, err := loadAnalyticsReport(client, sock, cfg, *days)
	if err != nil {
		fmt.Fprintf(os.Stderr, "stats failed: %v\n", err)
		return 1
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return 0
	}

	printStatsReport(rep)
	return 0
}

func loadAnalyticsReport(client *cache.Client, sock string, cfg config.Config, days int) (*analytics.Report, error) {
	if client != nil {
		if rep, err := client.AnalyticsReport(days); err == nil && rep != nil {
			return rep, nil
		}
	}

	now := time.Now()
	dbPath := cache.EffectiveAnalyticsDBPathForSocket(sock)
	if dbPath == "" {
		return analytics.EmptyReport("", now, days, cfg.AnalyticsRetentionDays), nil
	}
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return analytics.EmptyReport(dbPath, now, days, cfg.AnalyticsRetentionDays), nil
	}
	ro, err := analytics.Open(dbPath, analytics.Options{
		RetentionDays: cfg.AnalyticsRetentionDays,
		ReadOnly:      true,
	})
	if err != nil {
		return nil, err
	}
	defer ro.Close()
	return ro.QueryReport(now, days)
}

func runStatsPath(sock string) int {
	dbPath := cache.EffectiveAnalyticsDBPathForSocket(sock)
	if dbPath == "" {
		fmt.Println("(disabled)")
		return 0
	}
	fmt.Println(dbPath)
	return 0
}

func runStatsExport(client *cache.Client, sock string, args []string) int {
	fs := flag.NewFlagSet("stats export", flag.ContinueOnError)
	days := fs.Int("days", 90, "number of days to export (0 = all retained events)")
	format := fs.String("format", "jsonl", "export format: jsonl or csv")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected argument for stats export: %s\n\n", fs.Arg(0))
		printStatsUsage()
		return 2
	}
	if *days < 0 {
		fmt.Fprintln(os.Stderr, "--days must be >= 0")
		return 2
	}
	fmtLower := strings.ToLower(strings.TrimSpace(*format))
	if fmtLower != "jsonl" && fmtLower != "csv" {
		fmt.Fprintf(os.Stderr, "unsupported --format %q (use jsonl or csv)\n", *format)
		return 2
	}

	// If daemon is running, flush any buffered writes to SQLite WAL before streaming read-only.
	if client != nil {
		_ = client.FlushAnalytics()
	}

	dbPath := cache.EffectiveAnalyticsDBPathForSocket(sock)
	if dbPath == "" {
		fmt.Fprintln(os.Stderr, "analytics persistence is disabled for this socket/environment")
		return 1
	}
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		if fmtLower == "csv" {
			fmt.Println("id,timestamp,day,hour,channel,outcome,hit_source,caller,command,target_hint,miss_reason,size_bytes")
		}
		return 0
	}

	ro, err := analytics.Open(dbPath, analytics.Options{ReadOnly: true})
	if err != nil {
		fmt.Fprintf(os.Stderr, "open analytics db failed: %v\n", err)
		return 1
	}
	defer ro.Close()

	if _, err := ro.ExportEvents(os.Stdout, time.Now(), *days, fmtLower); err != nil {
		fmt.Fprintf(os.Stderr, "export failed: %v\n", err)
		return 1
	}
	return 0
}

func runStatsReset(client *cache.Client, sock string, args []string) int {
	fs := flag.NewFlagSet("stats reset", flag.ContinueOnError)
	eventsOnly := fs.Bool("events-only", false, "delete detailed events only and preserve permanent daily_stats")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected argument for stats reset: %s (did you mean --events-only?)\n\n", fs.Arg(0))
		printStatsUsage()
		return 2
	}

	if client != nil {
		if _, statusErr := client.Status(); statusErr == nil {
			if err := client.ResetAnalytics(*eventsOnly); err != nil {
				fmt.Fprintf(os.Stderr, "reset analytics failed: %v\n", err)
				return 1
			}
			if *eventsOnly {
				fmt.Println("Cleared detailed analytics events (daily summaries preserved).")
			} else {
				fmt.Println("Cleared all persisted analytics history and in-memory counters.")
			}
			return 0
		}
	}

	dbPath := cache.EffectiveAnalyticsDBPathForSocket(sock)
	if dbPath == "" {
		fmt.Println("Analytics persistence is disabled (nothing to reset).")
		return 0
	}
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		fmt.Println("No analytics database found (nothing to reset).")
		return 0
	}

	cfg := config.Load()
	rw, err := analytics.Open(dbPath, analytics.Options{
		RetentionDays:    cfg.AnalyticsRetentionDays,
		RecordTargetHint: cfg.AnalyticsRecordTargetHint,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "open analytics db failed: %v\n", err)
		return 1
	}
	resetErr := rw.Reset(*eventsOnly)
	_ = rw.Close()
	if resetErr != nil {
		fmt.Fprintf(os.Stderr, "reset analytics failed: %v\n", resetErr)
		return 1
	}
	if *eventsOnly {
		fmt.Println("Cleared detailed analytics events (daily summaries preserved).")
	} else {
		fmt.Println("Cleared all persisted analytics history.")
	}
	return 0
}

func printStatsReport(rep *analytics.Report) {
	windowLabel := "All time"
	if rep.Days > 0 {
		windowLabel = fmt.Sprintf("Last %d days (%s .. %s)", rep.Days, rep.FromDay, rep.ToDay)
	}
	fmt.Printf("Analytics Window: %s\n", windowLabel)
	if rep.DBPath != "" {
		fmt.Printf("Database:         %s\n", rep.DBPath)
	}
	retLabel := "forever"
	if rep.RetentionDays > 0 {
		retLabel = fmt.Sprintf("%dd (daily summaries kept forever)", rep.RetentionDays)
	}
	fmt.Printf("Retention:        %s · %d detailed events stored\n\n", retLabel, rep.EventCount)

	s := rep.Summary
	fmt.Printf("Window Summary:   %d hits / %d misses (%.1f%% hit rate, %d active day(s), ~%s saved)\n",
		s.Hits, s.Misses, s.HitRate, s.ActiveDays, time.Duration(s.EstimatedSavedSeconds)*time.Second)
	fmt.Printf("By Source:        preauth=%d · on-demand=%d · ssh-hit=%d · ssh-miss=%d · preauth-runs=%d\n",
		s.OpSnapshotHits, s.OpOndemandHits, s.SSHHits, s.SSHMisses, s.PreauthCount)

	l := rep.Lifetime
	fmt.Printf("Lifetime Total:   %d hits / %d misses (%.1f%% hit rate, %d active day(s))\n",
		l.Hits, l.Misses, l.HitRate, l.ActiveDays)

	if len(rep.Daily) > 0 {
		fmt.Println("\nDaily Breakdown:")
		fmt.Printf("  %-12s %8s %8s %9s %9s %8s %8s\n", "DATE", "HITS", "MISSES", "PREAUTH", "ONDEMAND", "SSH_HIT", "RATE")
		for _, d := range rep.Daily {
			rate := "--"
			if tot := d.Hits + d.Misses; tot > 0 {
				rate = fmt.Sprintf("%.1f%%", float64(d.Hits)/float64(tot)*100)
			}
			fmt.Printf("  %-12s %8d %8d %9d %9d %8d %8s\n",
				d.Day, d.Hits, d.Misses, d.OpSnapshotHits, d.OpOndemandHits, d.SSHHits, rate)
		}
	}

	if len(rep.TopCallers) > 0 {
		fmt.Println("\nTop Callers:")
		for _, c := range rep.TopCallers {
			fmt.Printf("  %-24s total=%-6d hits=%-6d misses=%d\n", c.Name, c.Total, c.Hits, c.Misses)
		}
	}

	if len(rep.TopTargets) > 0 {
		fmt.Println("\nTop Targets:")
		for _, t := range rep.TopTargets {
			fmt.Printf("  %-36s total=%-6d hits=%-6d misses=%d\n", t.Name, t.Total, t.Hits, t.Misses)
		}
	}

	if len(rep.MissReasons) > 0 {
		fmt.Println("\nMiss Reasons:")
		for _, r := range rep.MissReasons {
			fmt.Printf("  %-28s %d\n", r.Reason, r.Count)
		}
	}
}

func printStatsUsage() {
	fmt.Print(`Usage:
  1password-cli-cache stats [--days=30] [--json]               Show persistent multi-day analytics
  1password-cli-cache stats export [--days=90] [--format=jsonl|csv]  Export raw detailed events
  1password-cli-cache stats path                               Print SQLite analytics DB path
  1password-cli-cache stats reset [--events-only]              Clear persisted analytics data
`)
}

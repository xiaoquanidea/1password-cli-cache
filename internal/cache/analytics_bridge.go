package cache

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/analytics"
)

// EffectiveAnalyticsDBPath returns the SQLite analytics DB path for the active socket,
// or "" when analytics persistence should be disabled (e.g. isolated test sockets).
func EffectiveAnalyticsDBPath() string {
	return EffectiveAnalyticsDBPathForSocket(SocketPath())
}

// EffectiveAnalyticsDBPathForSocket enforces strict test isolation:
// any non-default daemon socket returns "" unless OP_CACHE_ANALYTICS_DB is explicitly set,
// preventing unit/E2E tests from ever writing to the user's real analytics database.
func EffectiveAnalyticsDBPathForSocket(daemonSockPath string) string {
	if custom := strings.TrimSpace(os.Getenv("OP_CACHE_ANALYTICS_DB")); custom != "" {
		if strings.EqualFold(custom, "none") || strings.EqualFold(custom, "off") {
			return ""
		}
		return custom
	}
	defaultSock := filepath.Clean(DefaultSocketPath())
	if customSock := strings.TrimSpace(os.Getenv("OP_CACHE_SOCK")); customSock != "" {
		if filepath.Clean(customSock) != defaultSock {
			return ""
		}
	}
	if strings.TrimSpace(daemonSockPath) != "" {
		if filepath.Clean(daemonSockPath) != defaultSock {
			return ""
		}
	}
	return analytics.DefaultDBPath()
}

func (d *Daemon) syncAnalytics(allowStart, hydrate bool) {
	d.analyticsSyncMu.Lock()
	defer d.analyticsSyncMu.Unlock()

	dbPath := EffectiveAnalyticsDBPathForSocket(d.sockPath)

	d.mu.Lock()
	want := allowStart && !d.stopping && d.cfg.AnalyticsEnabled && dbPath != ""
	retentionDays := d.cfg.AnalyticsRetentionDays
	recordTargetHint := d.cfg.AnalyticsRecordTargetHint
	cur := d.analytics
	d.mu.Unlock()

	if !want {
		if cur != nil {
			d.mu.Lock()
			if d.analytics == cur {
				d.analytics = nil
			}
			d.mu.Unlock()
			_ = cur.Close()
		}
		return
	}

	if cur != nil {
		cur.UpdateOptions(retentionDays, recordTargetHint)
		return
	}

	st, err := analytics.Open(dbPath, analytics.Options{
		RetentionDays:    retentionDays,
		RecordTargetHint: recordTargetHint,
	})
	if err != nil {
		return
	}

	var hy *analytics.HydratedState
	if hydrate {
		if h, herr := st.Hydrate(time.Now(), MaxEvents); herr == nil {
			hy = h
		}
	}

	d.mu.Lock()
	if d.stopping || !d.cfg.AnalyticsEnabled {
		d.mu.Unlock()
		_ = st.Close()
		return
	}
	d.analytics = st
	if hy != nil && d.hits == 0 && d.misses == 0 && len(d.events) == 0 {
		d.hits = hy.Hits
		d.misses = hy.Misses
		d.todayDate = hy.TodayDate
		d.todayHits = hy.TodayHits
		d.todayMisses = hy.TodayMisses
		for hk, pair := range hy.Hourly {
			d.hourly[hk] = &hourStat{hits: pair[0], misses: pair[1]}
		}
		for _, rec := range hy.Recent {
			evTime := time.Unix(rec.Timestamp, 0).In(time.Local)
			d.nextEventID++
			ev := ActivityEvent{
				ID:         fmt.Sprintf("ev-%d", d.nextEventID),
				Timestamp:  evTime.Format(time.RFC3339),
				Caller:     rec.Caller,
				Command:    rec.Command,
				TargetHint: rec.TargetHint,
				Outcome:    rec.Outcome,
				SizeBytes:  rec.SizeBytes,
				MissReason: rec.MissReason,
			}
			d.events = append(d.events, ev)
			d.eventTimes = append(d.eventTimes, evTime)
		}
	}
	d.mu.Unlock()
}

func (d *Daemon) persistEventLocked(evTime time.Time, channel, outcome, hitSource, caller, cmd, targetHint, missReason string, sizeBytes int) {
	if d.analytics == nil {
		return
	}
	if evTime.IsZero() {
		evTime = time.Now()
	}
	local := evTime.In(time.Local)
	d.analytics.Record(analytics.EventRecord{
		Timestamp:  local.Unix(),
		Day:        local.Format("2006-01-02"),
		Hour:       local.Format("2006-01-02T15"),
		Channel:    channel,
		Outcome:    outcome,
		HitSource:  hitSource,
		Caller:     caller,
		Command:    cmd,
		TargetHint: targetHint,
		MissReason: missReason,
		SizeBytes:  sizeBytes,
	})
}

func (d *Daemon) handleAnalytics(days int) Response {
	d.mu.Lock()
	st := d.analytics
	retentionDays := d.cfg.AnalyticsRetentionDays
	d.mu.Unlock()

	now := time.Now()
	if st != nil {
		rep, err := st.QueryReport(now, days)
		if err != nil {
			return Response{Status: "error", Error: err.Error()}
		}
		return Response{Status: "ok", Analytics: rep}
	}

	dbPath := EffectiveAnalyticsDBPathForSocket(d.sockPath)
	if dbPath == "" {
		return Response{Status: "ok", Analytics: analytics.EmptyReport("", now, days, retentionDays)}
	}
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		return Response{Status: "ok", Analytics: analytics.EmptyReport(dbPath, now, days, retentionDays)}
	}
	ro, err := analytics.Open(dbPath, analytics.Options{
		RetentionDays: retentionDays,
		ReadOnly:      true,
	})
	if err != nil {
		return Response{Status: "error", Error: err.Error()}
	}
	defer ro.Close()
	rep, err := ro.QueryReport(now, days)
	if err != nil {
		return Response{Status: "error", Error: err.Error()}
	}
	return Response{Status: "ok", Analytics: rep}
}

func (d *Daemon) handleAnalyticsFlush() Response {
	d.mu.Lock()
	st := d.analytics
	d.mu.Unlock()
	if st != nil {
		st.Flush()
	}
	return Response{Status: "ok"}
}

func (d *Daemon) handleAnalyticsReset(eventsOnly bool) Response {
	d.analyticsSyncMu.Lock()
	defer d.analyticsSyncMu.Unlock()

	d.mu.Lock()
	st := d.analytics
	retentionDays := d.cfg.AnalyticsRetentionDays
	recordTargetHint := d.cfg.AnalyticsRecordTargetHint
	d.mu.Unlock()

	if st != nil {
		if err := st.Reset(eventsOnly); err != nil {
			return Response{Status: "error", Error: err.Error()}
		}
	} else if dbPath := EffectiveAnalyticsDBPathForSocket(d.sockPath); dbPath != "" {
		if _, err := os.Stat(dbPath); err == nil {
			rw, err := analytics.Open(dbPath, analytics.Options{
				RetentionDays:    retentionDays,
				RecordTargetHint: recordTargetHint,
			})
			if err != nil {
				return Response{Status: "error", Error: err.Error()}
			}
			resetErr := rw.Reset(eventsOnly)
			_ = rw.Close()
			if resetErr != nil {
				return Response{Status: "error", Error: resetErr.Error()}
			}
		}
	}

	d.mu.Lock()
	d.events = d.events[:0]
	d.eventTimes = d.eventTimes[:0]
	if !eventsOnly {
		d.hits = 0
		d.misses = 0
		d.todayDate = time.Now().Format("2006-01-02")
		d.todayHits = 0
		d.todayMisses = 0
		d.hourly = make(map[string]*hourStat)
	}
	d.mu.Unlock()

	return Response{Status: "ok"}
}

package cache

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/config"
	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

func TestDaemonSnapshotResolutionAndLockPolicy(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "d.sock")

	cfg := config.Default()
	cfg.ClearOnScreenLock = true
	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("daemon start: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)

	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	listRaw := []byte(`[
		{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","tags":["dev"]},
		{"id":"i2","title":"Visa","vault":{"id":"v1","name":"Personal"},"category":"CREDIT_CARD"}
	]`)
	summaries, err := vaultindex.ParseItemSummaries(listRaw)
	if err != nil {
		t.Fatalf("ParseItemSummaries: %v", err)
	}
	fullMap, err := vaultindex.ParseItemStream([]byte(`
{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[
  {"id":"password","type":"CONCEALED","label":"password","value":"tok-999","reference":"op://Personal/GitLab/password"}
]}
`))
	if err != nil {
		t.Fatalf("ParseItemStream: %v", err)
	}

	snapSum, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:         vaultindex.ScopeWork,
		ScopeLabel:    vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		CallerHint:    "本应用 · 预授权",
		Categories:    vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds:    600,
		KeepOnLock:    true,
		VaultsRaw:     vaultsRaw,
		ItemSummaries: summaries,
		ItemFullJSONs: fullMap,
	})
	if err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}
	if !snapSum.Active || snapSum.ItemCount != 1 || !snapSum.KeepOnLock || len(snapSum.Items) != 1 {
		t.Fatalf("unexpected snapshot summary: %+v", snapSum)
	}

	// 1. op read resolves directly from encrypted snapshot without prior exact-key cache!
	res, data, _, err := client.AcquireWithQuery("k-read", []string{"read", "op://Personal/GitLab/password"}, "", "", 5*time.Second)
	if err != nil || res != AcquireHit || string(data) != "tok-999\n" {
		t.Fatalf("expected snapshot hit for op read, got res=%v data=%q err=%v", res, string(data), err)
	}

	// 2. op item get --format json resolves directly from encrypted snapshot!
	res, data, _, err = client.AcquireWithQuery("k-get", []string{"item", "get", "gitlab", "--format", "json"}, "", "", 5*time.Second)
	if err != nil || res != AcquireHit || !strings.Contains(string(data), "tok-999") {
		t.Fatalf("expected snapshot hit for item get, got res=%v data=%q err=%v", res, string(data), err)
	}

	// 3. Excluded Credit Card category MUST miss so real op handles it!
	res, _, tok, err := client.AcquireWithQuery("k-card", []string{"item", "get", "Visa", "--format", "json"}, "", "", 5*time.Second)
	if err != nil || res != AcquireMiss {
		t.Fatalf("expected miss for excluded credit card, got res=%v err=%v", res, err)
	}
	client.Abort("k-card", tok)

	// 4. Screen-lock clear MUST preserve snapshot when KeepOnLock == true, while STILL shredding on-demand entries!
	resOD, _, tokOD, _ := client.AcquireWithQuery("k-ondemand", nil, "", "", 5*time.Second)
	if resOD == AcquireMiss {
		_ = client.PutWithHint("k-ondemand", tokOD, 60*time.Second, []byte("temp"), "op read", "temp")
	}
	cleared, err := client.ClearWithSource("锁屏/休眠自动清空", "screen_lock")
	if err != nil || cleared != 1 {
		t.Fatalf("expected screen_lock clear to shred 1 on-demand entry while keeping snapshot, cleared=%d err=%v", cleared, err)
	}
	stats, err := client.Status()
	if err != nil || stats.Snapshot == nil || !stats.Snapshot.Active || stats.Entries != 0 {
		t.Fatalf("snapshot should remain active and on-demand entries cleared: %+v", stats)
	}

	// 5. DeleteSnapshotItem removes the last item, auto-retiring the empty snapshot!
	delOK, err := client.DeleteSnapshotItem("i1")
	if err != nil || !delOK {
		t.Fatalf("expected DeleteSnapshotItem(i1) = true, got %v err=%v", delOK, err)
	}
	statsAfterDel, _ := client.Status()
	if statsAfterDel.Snapshot != nil && statsAfterDel.Snapshot.Active {
		t.Fatalf("empty snapshot should auto-retire after removing last item: %+v", statsAfterDel.Snapshot)
	}
	res, _, tok2, err := client.AcquireWithQuery("k-read-after-del", []string{"read", "op://Personal/GitLab/password"}, "", "", 5*time.Second)
	if err != nil || res != AcquireMiss {
		t.Fatalf("expected miss after deleting i1 from index, got res=%v err=%v", res, err)
	}
	client.Abort("k-read-after-del", tok2)

	// 6. Manual clear MUST shred snapshot immediately!
	_, err = client.ClearWithReason("手动清空")
	if err != nil {
		t.Fatalf("manual clear failed: %v", err)
	}
	stats, err = client.Status()
	if err != nil || stats.Snapshot == nil || stats.Snapshot.Active {
		t.Fatalf("snapshot should be inactive after manual clear: %+v", stats.Snapshot)
	}

	// 7. Empty screen-lock clear MUST NOT add noisy audit events!
	evBefore := len(stats.RecentEvents)
	cleared, err = client.ClearWithSource("锁屏/休眠自动清空", "screen_lock")
	if err != nil || cleared != 0 {
		t.Fatalf("empty screen_lock clear failed: %v", err)
	}
	stats2, _ := client.Status()
	if len(stats2.RecentEvents) != evBefore {
		t.Fatalf("empty screen_lock clear should not pollute audit log: before=%d after=%d", evBefore, len(stats2.RecentEvents))
	}
}

func TestSurgicalInvalidationAndPassiveReconcile(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-mut-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	cfg := config.Default()
	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)
	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	item1 := []byte(`{"id":"i1","title":"GitLab","version":1,"updated_at":"2026-01-01T00:00:00Z","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"old-gitlab"}]}`)
	item2 := []byte(`{"id":"i2","title":"Prod DB","version":2,"updated_at":"2026-01-02T00:00:00Z","vault":{"id":"v1","name":"Personal"},"category":"DATABASE","fields":[{"id":"password","label":"password","value":"prod-secret"}]}`)
	item3 := []byte(`{"id":"i3","title":"Staging API","version":1,"updated_at":"2026-01-03T00:00:00Z","vault":{"id":"v1","name":"Personal"},"category":"API_CREDENTIAL","fields":[{"id":"credential","label":"credential","value":"tok-123"}]}`)

	payload := &vaultindex.SnapshotPayload{
		Scope:      "work",
		ScopeLabel: "工作与开发全量",
		Categories: []string{"Login", "Database", "API Credential"},
		TTLSeconds: 3600,
		KeepOnLock: true,
		VaultsRaw:  vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "GitLab", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, UpdatedAt: "2026-01-01T00:00:00Z", SummaryJSON: json.RawMessage(`{"id":"i1","title":"GitLab"}`)},
			{ID: "i2", Title: "Prod DB", VaultID: "v1", VaultName: "Personal", Category: "DATABASE", Version: 2, UpdatedAt: "2026-01-02T00:00:00Z", SummaryJSON: json.RawMessage(`{"id":"i2","title":"Prod DB"}`)},
			{ID: "i3", Title: "Staging API", VaultID: "v1", VaultName: "Personal", Category: "API_CREDENTIAL", Version: 1, UpdatedAt: "2026-01-03T00:00:00Z", SummaryJSON: json.RawMessage(`{"id":"i3","title":"Staging API"}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": item1, "i2": item2, "i3": item3},
	}
	if _, err := client.PutSnapshot(payload); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	// 1. item_create MUST preserve all 3 snapshot items while marking list stale!
	if _, err := client.InvalidateMutation("item_create", "", "Personal", "写操作自动失效 (op item create)"); err != nil {
		t.Fatalf("InvalidateMutation item_create: %v", err)
	}
	st, _ := client.Status()
	if st.Snapshot == nil || !st.Snapshot.Active || st.Snapshot.ItemCount != 3 {
		t.Fatalf("item_create must preserve all 3 snapshot items, got %+v", st.Snapshot)
	}
	// op read for i2 still hits RAM!
	res, data, _, err := client.AcquireWithQuery("k-i2", []string{"read", "op://Personal/Prod DB/password"}, "", "", 5*time.Second)
	if err != nil || res != AcquireHit || string(data) != "prod-secret\n" {
		t.Fatalf("expected Prod DB to stay cached after item_create, res=%v data=%q err=%v", res, string(data), err)
	}

	// 2. item_edit GitLab evicts ONLY GitLab (2 items remain; Prod DB + Staging API untouched!)
	if n, err := client.InvalidateMutation("item_edit", "GitLab", "Personal", "写操作自动失效 (op item edit)"); err != nil || n != 1 {
		t.Fatalf("item_edit GitLab = (%d, %v), want (1, nil)", n, err)
	}
	st, _ = client.Status()
	if st.Snapshot.ItemCount != 2 {
		t.Fatalf("expected 2 items remaining after editing GitLab, got %d", st.Snapshot.ItemCount)
	}

	// 2b. Cross-account passive reconcile MUST NOT evict primary-account snapshot items!
	otherAcctList := []vaultindex.ItemMeta{
		{ID: "x99", Title: "Foreign Account Secret", VaultID: "v-foreign", VaultName: "Foreign", Category: "LOGIN", Version: 1},
	}
	if evicted, err := client.ReconcileListWithScope(otherAcctList, "", "acct:foreign", true); err != nil || evicted != 0 {
		t.Fatalf("cross-account ReconcileListWithScope = (%d, %v), want (0, nil)", evicted, err)
	}
	st, _ = client.Status()
	if st.Snapshot == nil || !st.Snapshot.Active || st.Snapshot.ItemCount != 2 {
		t.Fatalf("cross-account reconcile must keep both primary snapshot items intact, got %+v", st.Snapshot)
	}

	// 3. Passive list reconcile detects remotely bumped version on Prod DB + remote deletion of Staging API + 1 new item!
	freshList := []vaultindex.ItemMeta{
		{ID: "i2", Title: "Prod DB", VaultID: "v1", VaultName: "Personal", Category: "DATABASE", Version: 3, UpdatedAt: "2026-01-05T00:00:00Z"},
		{ID: "i4", Title: "Brand New Key", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, UpdatedAt: "2026-01-05T00:00:00Z"},
	}
	evicted, err := client.ReconcileList(freshList, "", true)
	if err != nil || evicted != 2 {
		t.Fatalf("ReconcileList = (%d, %v), want (2, nil)", evicted, err)
	}
	// All remaining items (i2 updated + i3 deleted) were evicted -> empty snapshot auto-retired!
	st, _ = client.Status()
	if st.Snapshot != nil && st.Snapshot.Active {
		t.Fatalf("expected snapshot auto-retired after all remaining items were reconciled out, got %+v", st.Snapshot)
	}

	// 4. Zero-spam: subsequent mutations on empty cache MUST NOT add noisy clear events!
	evBefore := len(st.RecentEvents)
	if n, err := client.InvalidateMutation("item_delete", "non-existent", "", "写操作自动失效 (op item delete)"); err != nil || n != 0 {
		t.Fatalf("empty item_delete = (%d, %v), want (0, nil)", n, err)
	}
	if n, err := client.InvalidateMutation("full", "", "", "写操作自动失效 (op signout)"); err != nil || n != 0 {
		t.Fatalf("empty full mutate = (%d, %v), want (0, nil)", n, err)
	}
	stAfter, _ := client.Status()
	if len(stAfter.RecentEvents) != evBefore {
		t.Fatalf("empty mutations polluted audit log: before=%d after=%d", evBefore, len(stAfter.RecentEvents))
	}
}

func TestSleepSafeDualClockExpiryAndLastSnapshotEnd(t *testing.T) {
	// 1. Unit-test dual-clock semantics directly:
	//    a) Normal awake: not expired
	base := time.Now()
	expWall := wallClock(base).Add(10 * time.Minute)
	expMono := base.Add(10 * time.Minute)
	if isExpired(base.Add(5*time.Minute), expWall, expMono) {
		t.Fatal("should not be expired at +5m")
	}
	//    b) Simulated macOS sleep: wall clock advanced +15m (past expWall), while monotonic clock only advanced +2m!
	//       Construct a time.Time whose monotonic part is +2m and wall part is +15m by comparing against an older expWall.
	sleepExpWall := wallClock(base).Add(-5 * time.Minute) // wall deadline already 5m in the past
	sleepExpMono := base.Add(8 * time.Minute)             // monotonic deadline still 8m in the future (paused during sleep)
	if !isExpired(base, sleepExpWall, sleepExpMono) {
		t.Fatal("secret MUST expire when wall clock passes expiresAt across macOS sleep")
	}
	if rem := remainingDuration(base, sleepExpWall, sleepExpMono); rem != 0 {
		t.Fatalf("remainingDuration across expired sleep must be 0, got %v", rem)
	}
	//    c) Partial sleep: wall remaining 3m, mono remaining 8m -> remainingDuration must return min (3m) matching expires_at!
	partialWall := wallClock(base).Add(3 * time.Minute)
	if rem := remainingDuration(base, partialWall, sleepExpMono); rem < 2*time.Minute+59*time.Second || rem > 3*time.Minute+time.Second {
		t.Fatalf("expected ~3m wall remaining after partial sleep, got %v", rem)
	}
	//    d) Backward system clock jump: wall deadline looks 2h in the future, monotonic already passed -> MUST still expire!
	rollbackWall := wallClock(base).Add(2 * time.Hour)
	rollbackMono := base.Add(-1 * time.Second)
	if !isExpired(base, rollbackWall, rollbackMono) {
		t.Fatal("backward clock jump must NEVER extend TTL past monotonic deadline")
	}
	if rem := remainingDuration(base, rollbackWall, rollbackMono); rem != 0 {
		t.Fatalf("remainingDuration after monotonic expiry must be 0, got %v", rem)
	}

	// 2. Verify daemon records LastSnapshotEnd across expiration, mutation full-clear, list_only preservation, and clears on re-preauth!
	dir, err := os.MkdirTemp("/tmp", "opcs-end-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	d := NewDaemonWithConfig(sock, config.Default())
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()
	client := NewClient(sock)

	putOne := func(ttlSecs int64) {
		t.Helper()
		item1 := []byte(`{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"pw1"}]}`)
		_, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
			Scope:         "work",
			ScopeLabel:    "工作与开发全量",
			Categories:    []string{"Login"},
			TTLSeconds:    ttlSecs,
			KeepOnLock:    true,
			VaultsRaw:     []byte(`[{"id":"v1","name":"Personal"}]`),
			ItemSummaries: []vaultindex.ItemMeta{{ID: "i1", Title: "GitLab", VaultID: "v1", VaultName: "Personal", Category: "LOGIN"}},
			ItemFullJSONs: map[string][]byte{"i1": item1},
		})
		if err != nil {
			t.Fatalf("PutSnapshot: %v", err)
		}
	}

	putOne(3600)
	// list_only (e.g. op document edit) MUST preserve snapshot!
	if _, err := client.InvalidateMutation("list_only", "", "Personal", "写操作自动失效 (op document edit)"); err != nil {
		t.Fatalf("list_only invalidate: %v", err)
	}
	st, _ := client.Status()
	if st.Snapshot == nil || !st.Snapshot.Active || st.LastSnapshotEnd != nil {
		t.Fatalf("list_only must preserve snapshot and keep LastSnapshotEnd nil: snap=%+v end=%+v", st.Snapshot, st.LastSnapshotEnd)
	}

	// Simulate wall-clock sleep past expiry on the live daemon snapshot!
	d.mu.Lock()
	d.snapshot.expiresAt = wallClock(time.Now()).Add(-2 * time.Second)
	d.mu.Unlock()
	stExp, _ := client.Status()
	if stExp.Snapshot != nil && stExp.Snapshot.Active {
		t.Fatalf("snapshot should have expired after wall clock passed expiresAt")
	}
	if stExp.LastSnapshotEnd == nil || stExp.LastSnapshotEnd.Kind != "expired" || stExp.LastSnapshotEnd.ItemCount != 1 {
		t.Fatalf("expected LastSnapshotEnd(kind=expired, items=1), got %+v", stExp.LastSnapshotEnd)
	}

	// Re-preauth clears LastSnapshotEnd; global mutation sets LastSnapshotEnd(kind=mutation)!
	putOne(3600)
	stActive, _ := client.Status()
	if stActive.LastSnapshotEnd != nil {
		t.Fatalf("expected LastSnapshotEnd cleared once new snapshot is active, got %+v", stActive.LastSnapshotEnd)
	}
	if _, err := client.InvalidateMutation("full", "", "", "写操作自动失效 (op vault delete)"); err != nil {
		t.Fatalf("full mutation: %v", err)
	}
	stMut, _ := client.Status()
	if stMut.LastSnapshotEnd == nil || stMut.LastSnapshotEnd.Kind != "mutation" || !strings.Contains(stMut.LastSnapshotEnd.Reason, "vault delete") {
		t.Fatalf("expected LastSnapshotEnd(kind=mutation), got %+v", stMut.LastSnapshotEnd)
	}
}

func TestReconcileVaultHealAccountScopeAndNestedTags(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-heal-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	d := NewDaemonWithConfig(sock, config.Default())
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()
	client := NewClient(sock)

	i1JSON := []byte(`{"id":"i1","title":"Personal App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"pw1"}]}`)
	i2JSON := []byte(`{"id":"i2","title":"Work App","vault":{"id":"v2","name":"Work"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"pw2"}]}`)
	_, err = client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:       "work",
		ScopeLabel:  "工作与开发全量",
		Categories:  []string{"Login"},
		TagsFilter:  []string{"work"},
		TTLSeconds:  3600,
		KeepOnLock:  true,
		VaultsRaw:   []byte(`[{"id":"v1","name":"Personal"},{"id":"v2","name":"Work"}]`),
		WhoamiRaw:   []byte(`{"url":"https://my.1password.com","email":"alice@example.com","user_uuid":"u-1","account_uuid":"acc-1"}`),
		AccountsRaw: []byte(`[{"url":"https://my.1password.com","email":"alice@example.com","user_uuid":"u-1","account_uuid":"acc-1","shorthand":"my"}]`),
		IncompleteVaults: []vaultindex.IncompleteScope{
			{VaultID: "v1", VaultName: "Personal"},
			{VaultID: "v2", VaultName: "Work"},
		},
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "Personal App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Tags: []string{"work"}, Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Personal App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","tags":["work"]}`)},
			{ID: "i2", Title: "Work App", VaultID: "v2", VaultName: "Work", Category: "LOGIN", Tags: []string{"work"}, Version: 1, SummaryJSON: []byte(`{"id":"i2","title":"Work App","vault":{"id":"v2","name":"Work"},"category":"LOGIN","tags":["work"]}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": i1JSON, "i2": i2JSON},
	})
	if err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	// Single-vault reconcile on Personal using explicit same-account shorthand ("my") heals ONLY Personal
	// and detects a new item with nested tag "work/ai"!
	personalFresh := []vaultindex.ItemMeta{
		{ID: "i1", Title: "Personal App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Tags: []string{"work"}, Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Personal App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","tags":["work"]}`)},
		{ID: "i3", Title: "Nested Tag App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Tags: []string{"work/ai"}, Version: 1, SummaryJSON: []byte(`{"id":"i3","title":"Nested Tag App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","tags":["work/ai"]}`)},
	}
	sameAcctScope := vaultindex.AccountScopeKey([]string{"--account", "my"}, nil)
	if _, err := client.ReconcileListWithScope(personalFresh, "Personal", sameAcctScope, false); err != nil {
		t.Fatalf("ReconcileListWithScope(Personal): %v", err)
	}

	// Personal list MUST now hit snapshot (healed!) and include Nested Tag App.
	resPersonal, dataPersonal, _, _, missPersonal, err := client.AcquireWithQueryEx(
		"k-list-personal",
		[]string{"item", "list", "--vault", "Personal", "--tags", "work", "--format", "json"},
		"", "", "", 5*time.Second,
	)
	if err != nil || resPersonal != AcquireHit || !strings.Contains(string(dataPersonal), "Nested Tag App") {
		t.Fatalf("expected Personal list hit with Nested Tag App, got res=%v miss=%q err=%v data=%q", resPersonal, missPersonal, err, string(dataPersonal))
	}

	// Work list MUST still miss (Work vault was not reconciled yet!).
	resWork, _, tokWork, _, missWork, err := client.AcquireWithQueryEx(
		"k-list-work",
		[]string{"item", "list", "--vault", "Work", "--tags", "work", "--format", "json"},
		"", "", "", 5*time.Second,
	)
	if err != nil || resWork != AcquireMiss || missWork != "incomplete_vault" {
		t.Fatalf("expected Work list to remain incomplete_vault, got res=%v miss=%q err=%v", resWork, missWork, err)
	}
	client.Abort("k-list-work", tokWork)

	// NewItemsDetected should include the nested-tag item i3, and IncompleteVaults should only have Work.
	st, err := client.Status()
	if err != nil || st.Snapshot == nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Snapshot.NewItemsDetected != 1 {
		t.Fatalf("expected NewItemsDetected=1 (nested tag work/ai), got %d", st.Snapshot.NewItemsDetected)
	}
	if len(st.Snapshot.IncompleteVaults) != 1 || st.Snapshot.IncompleteVaults[0] != "Work" {
		t.Fatalf("expected IncompleteVaults=[Work], got %v", st.Snapshot.IncompleteVaults)
	}

	// Conservative no-SummaryJSON compatibility: reconciling Work WITHOUT SummaryJSON MUST NOT
	// heal Work's MissingScopes or overwrite ListItems with empty SummaryJSON!
	workNoSummary := []vaultindex.ItemMeta{
		{ID: "i2", Title: "Work App", VaultID: "v2", VaultName: "Work", Category: "LOGIN", Tags: []string{"work"}, Version: 1},
	}
	if _, err := client.ReconcileListWithScope(workNoSummary, "Work", sameAcctScope, false); err != nil {
		t.Fatalf("ReconcileListWithScope(Work without SummaryJSON): %v", err)
	}
	resWorkStillMiss, _, tokWork2, _, missWork2, err := client.AcquireWithQueryEx(
		"k-list-work-nosum",
		[]string{"item", "list", "--vault", "Work", "--tags", "work", "--format", "json"},
		"", "", "", 5*time.Second,
	)
	if err != nil || resWorkStillMiss != AcquireMiss || missWork2 != "incomplete_vault" {
		t.Fatalf("no-SummaryJSON reconcile must stay conservative (incomplete_vault), got res=%v miss=%q err=%v", resWorkStillMiss, missWork2, err)
	}
	client.Abort("k-list-work-nosum", tokWork2)

	// Cross-vault move of a ListItems-only item (i3 was only in ListItems under Personal, NOT in cipherItems):
	// move i3 from Personal -> Work and reconcile Work ONLY -> MUST deduplicate by ID (no ghost in Personal,
	// no duplicate in unfiltered list, and `op item get i3` returns item_not_in_snapshot, NOT ambiguous_item!).
	workMovedFresh := []vaultindex.ItemMeta{
		{ID: "i2", Title: "Work App", VaultID: "v2", VaultName: "Work", Category: "LOGIN", Tags: []string{"work"}, Version: 1, SummaryJSON: []byte(`{"id":"i2","title":"Work App","vault":{"id":"v2","name":"Work"},"category":"LOGIN","tags":["work"]}`)},
		{ID: "i3", Title: "Nested Tag App", VaultID: "v2", VaultName: "Work", Category: "LOGIN", Tags: []string{"work/ai"}, Version: 2, SummaryJSON: []byte(`{"id":"i3","title":"Nested Tag App","vault":{"id":"v2","name":"Work"},"category":"LOGIN","tags":["work/ai"]}`)},
	}
	if _, err := client.ReconcileListWithScope(workMovedFresh, "Work", sameAcctScope, false); err != nil {
		t.Fatalf("ReconcileListWithScope(Work moved i3): %v", err)
	}

	// Personal list must NO LONGER contain moved item i3.
	resPersonalAfterMove, dataPersonalAfterMove, _, _, missPAfter, err := client.AcquireWithQueryEx(
		"k-list-personal-after-move",
		[]string{"item", "list", "--vault", "Personal", "--tags", "work", "--format", "json"},
		"", "", "", 5*time.Second,
	)
	if err != nil || resPersonalAfterMove != AcquireHit || strings.Contains(string(dataPersonalAfterMove), `"i3"`) {
		t.Fatalf("Personal list must drop moved item i3, got res=%v miss=%q data=%q", resPersonalAfterMove, missPAfter, string(dataPersonalAfterMove))
	}

	// Unfiltered list must now hit (both vaults healed!) and contain i3 EXACTLY ONCE (under Work).
	resAllAfterMove, dataAllAfterMove, _, _, missAllAfter, err := client.AcquireWithQueryEx(
		"k-list-all-after-move",
		[]string{"item", "list", "--tags", "work", "--format", "json"},
		"", "", "", 5*time.Second,
	)
	if err != nil || resAllAfterMove != AcquireHit || strings.Count(string(dataAllAfterMove), `"i3"`) != 1 {
		t.Fatalf("unfiltered list must hit with exactly one i3, got res=%v miss=%q count=%d data=%q",
			resAllAfterMove, missAllAfter, strings.Count(string(dataAllAfterMove), `"i3"`), string(dataAllAfterMove))
	}

	// `op item get i3` without --vault must resolve uniquely to item_not_in_snapshot (NOT ambiguous_item!).
	resGetMoved, _, tokGetMoved, _, missGetMoved, err := client.AcquireWithQueryEx(
		"k-get-moved-i3",
		[]string{"item", "get", "i3", "--format", "json"},
		"", "", "", 5*time.Second,
	)
	if err != nil || resGetMoved != AcquireMiss || missGetMoved != "item_not_in_snapshot" {
		t.Fatalf("expected item_not_in_snapshot (not ambiguous_item) for moved i3, got res=%v miss=%q err=%v", resGetMoved, missGetMoved, err)
	}
	client.Abort("k-get-moved-i3", tokGetMoved)
}

func TestConcurrentIncrementalSyncDuringInflightMiss(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-race-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")

	cfg := config.Default()
	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)
	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	existingJSON := []byte(`{"id":"i1","title":"Existing App","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"old-pass"}]}`)
	newDBJSON := []byte(`{"id":"i2","title":"Example DB","version":1,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["work/ops"],"fields":[{"id":"password","label":"password","value":"db-pass"}]}`)

	// Initial snapshot has only Existing App.
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      vaultindex.ScopeWork,
		ScopeLabel: vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		CallerHint: "本应用 · 预授权",
		Categories: vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds: 600,
		KeepOnLock: true,
		VaultsRaw:  vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "Existing App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Existing App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN"}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": existingJSON},
	}); err != nil {
		t.Fatalf("initial PutSnapshot: %v", err)
	}

	// Step 1: Client queries Example DB before incremental sync -> misses with item_not_found and blocks waiting for real op.
	res, _, tok, _, missReason, err := client.AcquireWithQueryEx(
		"k-get-example-db",
		[]string{"item", "get", "Example DB", "--format", "json"},
		"", "", "", 10*time.Second,
	)
	if err != nil || res != AcquireMiss || missReason != "item_not_found" {
		t.Fatalf("expected item_not_found miss before sync, got res=%v reason=%q err=%v", res, missReason, err)
	}

	// Cross a 1s RFC3339 boundary so event timestamps are strictly distinct.
	time.Sleep(1100 * time.Millisecond)

	// Step 2: Incremental sync completes and includes Example DB (reusing i1).
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      vaultindex.ScopeWork,
		ScopeLabel: vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		CallerHint: "本应用 · 预授权",
		Categories: vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds: 600,
		KeepOnLock: true,
		VaultsRaw:  vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "Existing App", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Existing App","vault":{"id":"v1","name":"Personal"},"category":"LOGIN"}`)},
			{ID: "i2", Title: "Example DB", VaultID: "v1", VaultName: "Personal", Category: "DATABASE", Version: 1, Tags: []string{"work/ops"}, SummaryJSON: []byte(`{"id":"i2","title":"Example DB","vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["work/ops"]}`)},
		},
		ItemFullJSONs: map[string][]byte{"i2": newDBJSON},
		ReuseIDs:      []string{"i1"},
	}); err != nil {
		t.Fatalf("incremental PutSnapshot: %v", err)
	}

	time.Sleep(1100 * time.Millisecond)

	// Step 3: Late real op from Step 1 finishes and submits PutWithHint.
	if err := client.PutWithHint("k-get-example-db", tok, 600*time.Second, newDBJSON, "op item get", "Example DB (Personal)"); err != nil {
		t.Fatalf("late PutWithHint: %v", err)
	}

	stats, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if stats.Snapshot == nil || !stats.Snapshot.Active || stats.Snapshot.ItemCount != 2 {
		t.Fatalf("expected active snapshot with 2 items, got %+v", stats.Snapshot)
	}
	if stats.Snapshot.NewItemsDetected != 0 {
		t.Fatalf("expected NewItemsDetected=0 after incremental sync already loaded Example DB, got %d", stats.Snapshot.NewItemsDetected)
	}
	if stats.Entries != 0 {
		t.Fatalf("expected 0 redundant on-demand entries when Example DB is already in newer snapshot, got %d (%+v)", stats.Entries, stats.Items)
	}

	// Also verify URL-encoded op:// target hints match the synced snapshot item.
	if target, vault := parseTargetAndVaultHint("op://Personal/Example%20DB/password?attribute=label"); target != "Example DB" || vault != "Personal" {
		t.Fatalf("parseTargetAndVaultHint failed to unescape op:// ref: target=%q vault=%q", target, vault)
	}

	// Verify cross-account PutWithHint never pollutes this snapshot's NewItemsDetected.
	resCross, _, tokCross, _, _, err := client.AcquireWithQueryEx(
		"k-cross-acct-get",
		[]string{"item", "get", "Other Acct Secret", "--format", "json"},
		"--account=other.1password.com", "", "", 5*time.Second,
	)
	if err != nil || resCross != AcquireMiss {
		t.Fatalf("expected cross-account miss, got res=%v err=%v", resCross, err)
	}
	if err := client.PutWithHint("k-cross-acct-get", tokCross, 60*time.Second, []byte(`{"id":"other1","title":"Other Acct Secret"}`), "op item get", "Other Acct Secret (Personal)"); err != nil {
		t.Fatalf("cross-account PutWithHint: %v", err)
	}
	statsAfterCross, err := client.Status()
	if err != nil {
		t.Fatalf("Status after cross-account put: %v", err)
	}
	if statsAfterCross.Snapshot == nil || statsAfterCross.Snapshot.NewItemsDetected != 0 {
		t.Fatalf("cross-account put must not pollute NewItemsDetected, got %+v", statsAfterCross.Snapshot)
	}

	// Verify event timeline order (recent_events is newest-first):
	// incremental sync (preauth) MUST appear BEFORE (newer than) the earlier item_not_found miss.
	syncIdx, missIdx := -1, -1
	for i, ev := range stats.RecentEvents {
		if ev.Outcome == "preauth" && ev.Command == "增量同步" && syncIdx == -1 {
			syncIdx = i
		}
		if ev.Outcome == "miss" && ev.Command == "op item get" && strings.Contains(ev.TargetHint, "Example DB") && missIdx == -1 {
			missIdx = i
		}
	}
	if syncIdx == -1 || missIdx == -1 {
		t.Fatalf("expected both incremental sync and miss events, got %+v", stats.RecentEvents)
	}
	if syncIdx >= missIdx {
		t.Fatalf("timeline inverted: incremental sync (idx=%d ts=%s) must be newer than earlier miss (idx=%d ts=%s)",
			syncIdx, stats.RecentEvents[syncIdx].Timestamp, missIdx, stats.RecentEvents[missIdx].Timestamp)
	}
	if stats.RecentEvents[missIdx].Timestamp >= stats.RecentEvents[syncIdx].Timestamp {
		t.Fatalf("miss timestamp (%s) must be strictly earlier than incremental sync timestamp (%s)",
			stats.RecentEvents[missIdx].Timestamp, stats.RecentEvents[syncIdx].Timestamp)
	}
}

func TestNonMissingMissReasonDoesNotFlagNewItemsDetected(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-nonmiss-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")

	d := NewDaemonWithConfig(sock, config.Default())
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)
	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	itemJSON := []byte(`{"id":"i1","title":"GitLab","version":1,"vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"tok-1"}]}`)

	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      vaultindex.ScopeWork,
		ScopeLabel: vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		Categories: vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds: 600,
		VaultsRaw:  vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "GitLab", VaultID: "v1", VaultName: "Personal", Category: "LOGIN", Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN"}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": itemJSON},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	// 1. Unsupported flag (e.g. --iso-timestamps) misses snapshot even though item exists -> MUST NOT flag new_items_detected.
	res, _, tok, _, reason, err := client.AcquireWithQueryEx(
		"k-iso",
		[]string{"item", "get", "GitLab", "--format", "json", "--iso-timestamps"},
		"", "", "", 5*time.Second,
	)
	if err != nil || res != AcquireMiss || reason != "unsupported_command_or_flag" {
		t.Fatalf("expected unsupported_command_or_flag miss, got res=%v reason=%q err=%v", res, reason, err)
	}
	if err := client.PutWithHint("k-iso", tok, 60*time.Second, itemJSON, "op item get", "GitLab (Personal)"); err != nil {
		t.Fatalf("PutWithHint: %v", err)
	}

	// 2. bypass_env (empty args) misses snapshot -> MUST NOT flag new_items_detected.
	res2, _, tok2, _, reason2, err := client.AcquireWithQueryEx("k-bypass-env", nil, "", "", "", 5*time.Second)
	if err != nil || res2 != AcquireMiss || reason2 != "bypass_env" {
		t.Fatalf("expected bypass_env miss, got res=%v reason=%q err=%v", res2, reason2, err)
	}
	if err := client.PutWithHint("k-bypass-env", tok2, 60*time.Second, itemJSON, "op item get", "GitLab (Personal)"); err != nil {
		t.Fatalf("PutWithHint bypass_env: %v", err)
	}

	stats, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if stats.Snapshot == nil || stats.Snapshot.NewItemsDetected != 0 {
		t.Fatalf("non-missing miss reasons must not flag NewItemsDetected, got %+v", stats.Snapshot)
	}
}

func TestItemEditOutOfScopeAndBudgetGuard(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-scope-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")

	cfg := config.Default()
	d := NewDaemonWithConfig(sock, cfg)
	d.mu.Lock()
	d.cfg.MaxTotalBytes = 1024 // tight budget to exercise budget guard
	d.mu.Unlock()
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)
	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	item1 := []byte(`{"id":"i1","title":"Work DB","version":1,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["work"],"fields":[{"id":"password","label":"password","value":"old-work-pw"}]}`)

	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      vaultindex.ScopeWork,
		ScopeLabel: vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		Categories: vaultindex.PresetCategories(vaultindex.ScopeWork),
		TagsFilter: []string{"work"},
		TTLSeconds: 600,
		VaultsRaw:  vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "Work DB", VaultID: "v1", VaultName: "Personal", Category: "DATABASE", Tags: []string{"work"}, Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Work DB","vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["work"]}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": item1},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	// 1. Editing i1 so its tags no longer match snapshot TagsFilter=["work"] MUST evict old i1 instead of leaving stale data.
	outOfScopeJSON := []byte(`{"id":"i1","title":"Work DB","version":2,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["personal"],"fields":[{"id":"password","label":"password","value":"new-personal-pw"}]}`)
	metaOut, sanitizedOut, ok := vaultindex.ParseSingleItem(outOfScopeJSON)
	if !ok {
		t.Fatalf("ParseSingleItem failed")
	}
	if _, err := client.InvalidateMutationWithUpsert("item_edit", "Work DB", "Personal", "写操作自动失效 (op item edit)", "", &metaOut, sanitizedOut); err != nil {
		t.Fatalf("InvalidateMutationWithUpsert out-of-scope edit: %v", err)
	}
	resAfterEdit, _, tokAfterEdit, _, _, err := client.AcquireWithQueryEx("k-after-out-of-scope-edit", []string{"item", "get", "Work DB", "--format", "json"}, "", "", "", 5*time.Second)
	if err != nil || resAfterEdit != AcquireMiss {
		t.Fatalf("out-of-scope edited item must be evicted from snapshot, got res=%v err=%v", resAfterEdit, err)
	}
	client.Abort("k-after-out-of-scope-edit", tokAfterEdit)

	// 2. Re-populate snapshot and verify oversized create payload respects MaxTotalBytes and falls back cleanly.
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:      vaultindex.ScopeWork,
		ScopeLabel: vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		Categories: vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds: 600,
		VaultsRaw:  vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{
			{ID: "i1", Title: "Work DB", VaultID: "v1", VaultName: "Personal", Category: "DATABASE", Tags: []string{"work"}, Version: 1, SummaryJSON: []byte(`{"id":"i1","title":"Work DB","vault":{"id":"v1","name":"Personal"},"category":"DATABASE","tags":["work"]}`)},
		},
		ItemFullJSONs: map[string][]byte{"i1": item1},
	}); err != nil {
		t.Fatalf("PutSnapshot 2: %v", err)
	}

	hugeVal := strings.Repeat("A", 1200)
	hugeJSON := []byte(`{"id":"i2","title":"Huge DB","version":1,"vault":{"id":"v1","name":"Personal"},"category":"DATABASE","fields":[{"id":"notes","label":"notes","value":"` + hugeVal + `"}]}`)
	metaHuge, sanitizedHuge, ok := vaultindex.ParseSingleItem(hugeJSON)
	if !ok {
		t.Fatalf("ParseSingleItem huge failed")
	}
	if _, err := client.InvalidateMutationWithUpsert("item_create", "", "Personal", "写操作自动失效 (op item create)", "", &metaHuge, sanitizedHuge); err != nil {
		t.Fatalf("InvalidateMutationWithUpsert huge create: %v", err)
	}
	st, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Snapshot == nil || st.Snapshot.ItemCount != 1 {
		t.Fatalf("oversized create must not exceed budget or corrupt snapshot, got %+v", st.Snapshot)
	}
	resList, _, tokList, _, missList, err := client.AcquireWithQueryEx("k-list-after-huge", []string{"item", "list", "--vault", "Personal", "--format", "json"}, "", "", "", 5*time.Second)
	if err != nil || resList != AcquireMiss || missList != "incomplete_vault" {
		t.Fatalf("rejected budget upsert should fall back to incomplete_vault, got res=%v miss=%q err=%v", resList, missList, err)
	}
	client.Abort("k-list-after-huge", tokList)
}

func TestOnDemandAlignsToActiveSnapshotAndUnifiedTTL(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-utl-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")

	cfg := config.Default()
	cfg.TTLSeconds = 12 * 3600           // simulate legacy mismatched config
	cfg.PreauthTTLSeconds = 3 * 24 * 3600 // 3 days unified duration
	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)
	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	item1 := []byte(`{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"tok-1"}]}`)

	// 1. Install active 2-day snapshot.
	snapSum, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:         vaultindex.ScopeWork,
		ScopeLabel:    vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		Categories:    vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds:    2 * 24 * 3600,
		KeepOnLock:    true,
		VaultsRaw:     vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{{ID: "i1", Title: "GitLab", VaultID: "v1", VaultName: "Personal", Category: "LOGIN"}},
		ItemFullJSONs: map[string][]byte{"i1": item1},
	})
	if err != nil || !snapSum.Active {
		t.Fatalf("PutSnapshot: sum=%+v err=%v", snapSum, err)
	}

	// 2. On-demand secret read with TTL=0 MUST align to active snapshot's exact expiry.
	res, _, tok, err := client.Acquire("k-align-snap")
	if err != nil || res != AcquireMiss {
		t.Fatalf("Acquire k-align-snap: res=%v err=%v", res, err)
	}
	if err := client.PutWithHint("k-align-snap", tok, 0, []byte("extra-secret"), "op read", "Extra"); err != nil {
		t.Fatalf("PutWithHint k-align-snap: %v", err)
	}

	// 3. Explicit short TTL (e.g. list_ttl=60s) MUST keep its own short TTL.
	resL, _, tokL, err := client.Acquire("k-short-list")
	if err != nil || resL != AcquireMiss {
		t.Fatalf("Acquire k-short-list: res=%v err=%v", resL, err)
	}
	if err := client.PutWithHint("k-short-list", tokL, 60*time.Second, []byte("[]"), "op item list", "共 0 项"); err != nil {
		t.Fatalf("PutWithHint k-short-list: %v", err)
	}

	st, err := client.Status()
	if err != nil || len(st.Items) != 2 {
		t.Fatalf("Status: items=%d err=%v", len(st.Items), err)
	}
	var aligned, shortList *CachedItemSummary
	for i := range st.Items {
		switch st.Items[i].Summary {
		case "op read":
			aligned = &st.Items[i]
		case "op item list":
			shortList = &st.Items[i]
		}
	}
	if aligned == nil || shortList == nil {
		t.Fatalf("expected both aligned and shortList items, got %+v", st.Items)
	}
	if aligned.ExpiresAt != st.Snapshot.ExpiresAt {
		t.Fatalf("on-demand entry did not align with snapshot expiry: entry=%s snap=%s", aligned.ExpiresAt, st.Snapshot.ExpiresAt)
	}
	if shortList.TTLSeconds != 60 || shortList.RemainingSeconds > 60 {
		t.Fatalf("explicit short list TTL was not preserved: %+v", shortList)
	}

	// 4. After clearing snapshot (no active snapshot), TTL=0 uses unified PreauthTTLSeconds (3d).
	if _, err := client.ClearWithReason("manual"); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	res2, _, tok2, err := client.Acquire("k-no-snap")
	if err != nil || res2 != AcquireMiss {
		t.Fatalf("Acquire k-no-snap: res=%v err=%v", res2, err)
	}
	if err := client.PutWithHint("k-no-snap", tok2, 0, []byte("standalone"), "op read", "Standalone"); err != nil {
		t.Fatalf("PutWithHint k-no-snap: %v", err)
	}
	st2, err := client.Status()
	if err != nil || len(st2.Items) != 1 {
		t.Fatalf("Status after clear: %+v err=%v", st2, err)
	}
	if st2.Items[0].TTLSeconds != 3*24*3600 {
		t.Fatalf("expected unified 3d TTL without active snapshot, got %d", st2.Items[0].TTLSeconds)
	}
}

func TestReloadConfigSyncsActiveSnapshotKeepOnLock(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-locksync-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfgPath := filepath.Join(dir, "config.json")
	t.Setenv("OP_CACHE_CONFIG", cfgPath)

	cfg := config.Default()
	cfg.ClearOnScreenLock = false
	cfg.PreauthKeepOnLock = true
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo: %v", err)
	}

	sock := filepath.Join(dir, "d.sock")
	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)
	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	item1 := []byte(`{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"tok-1"}]}`)

	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:         vaultindex.ScopeWork,
		ScopeLabel:    vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		Categories:    vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds:    3600,
		KeepOnLock:    true,
		VaultsRaw:     vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{{ID: "i1", Title: "GitLab", VaultID: "v1", VaultName: "Personal", Category: "LOGIN"}},
		ItemFullJSONs: map[string][]byte{"i1": item1},
	}); err != nil {
		t.Fatalf("PutSnapshot: %v", err)
	}

	// Switch unified lock policy to "clear immediately on lock" and reload config.
	cfg.ClearOnScreenLock = true
	cfg.PreauthKeepOnLock = false
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo updated: %v", err)
	}
	st, err := client.ReloadConfig()
	if err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	if st.Snapshot == nil || !st.Snapshot.Active || st.Snapshot.KeepOnLock {
		t.Fatalf("expected active snapshot keep_on_lock to flip to false immediately, got %+v", st.Snapshot)
	}

	// Screen lock MUST now shred the active snapshot immediately without needing re-preauth.
	cleared, err := client.ClearWithSource("锁屏/休眠自动清空", "screen_lock")
	if err != nil || cleared != 1 {
		t.Fatalf("expected screen_lock to shred snapshot immediately, cleared=%d err=%v", cleared, err)
	}
	stAfter, err := client.Status()
	if err != nil || (stAfter.Snapshot != nil && stAfter.Snapshot.Active) {
		t.Fatalf("expected snapshot shredded after screen_lock, got %+v", stAfter.Snapshot)
	}
}

func TestReloadConfigLegacyFalseFalseToClearOnLockAndPreserveCLIOverride(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "opcs-lockedge-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfgPath := filepath.Join(dir, "config.json")
	t.Setenv("OP_CACHE_CONFIG", cfgPath)

	// 1. Legacy (clear_on_screen_lock=false, preauth_keep_on_lock=false) with active keepOnLock=true snapshot
	//    transitioning to unified "clear on lock" (true, false) MUST flip snapshot.keepOnLock=false and clear on lock.
	cfg := config.Default()
	cfg.ClearOnScreenLock = false
	cfg.PreauthKeepOnLock = false
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo initial: %v", err)
	}

	sock := filepath.Join(dir, "d.sock")
	d := NewDaemonWithConfig(sock, cfg)
	if err := d.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	defer d.Stop()

	client := NewClient(sock)
	vaultsRaw := []byte(`[{"id":"v1","name":"Personal"}]`)
	item1 := []byte(`{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[{"id":"password","label":"password","value":"tok-1"}]}`)

	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:         vaultindex.ScopeWork,
		ScopeLabel:    vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		Categories:    vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds:    3600,
		KeepOnLock:    true,
		VaultsRaw:     vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{{ID: "i1", Title: "GitLab", VaultID: "v1", VaultName: "Personal", Category: "LOGIN"}},
		ItemFullJSONs: map[string][]byte{"i1": item1},
	}); err != nil {
		t.Fatalf("PutSnapshot 1: %v", err)
	}

	cfg.ClearOnScreenLock = true
	cfg.PreauthKeepOnLock = false
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo clear-on-lock: %v", err)
	}
	st, err := client.ReloadConfig()
	if err != nil {
		t.Fatalf("ReloadConfig 1: %v", err)
	}
	if st.Snapshot == nil || !st.Snapshot.Active || st.Snapshot.KeepOnLock {
		t.Fatalf("expected legacy (false,false)->(true,false) to flip snapshot keep_on_lock=false, got %+v", st.Snapshot)
	}
	cleared, err := client.ClearWithSource("锁屏/休眠自动清空", "screen_lock")
	if err != nil || cleared != 1 {
		t.Fatalf("expected screen_lock to shred snapshot after legacy transition, cleared=%d err=%v", cleared, err)
	}

	// 2. Unrelated config reload (e.g. MaxEntries/TTL) MUST NOT overwrite a CLI --keep-on-lock=false snapshot
	//    when PreauthKeepOnLock is unchanged (true).
	cfg.ClearOnScreenLock = true
	cfg.PreauthKeepOnLock = true
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo keep=true: %v", err)
	}
	if _, err := client.ReloadConfig(); err != nil {
		t.Fatalf("ReloadConfig keep=true: %v", err)
	}
	if _, err := client.PutSnapshot(&vaultindex.SnapshotPayload{
		Scope:         vaultindex.ScopeWork,
		ScopeLabel:    vaultindex.ScopeDisplayName(vaultindex.ScopeWork),
		Categories:    vaultindex.PresetCategories(vaultindex.ScopeWork),
		TTLSeconds:    3600,
		KeepOnLock:    false, // explicit CLI override
		VaultsRaw:     vaultsRaw,
		ItemSummaries: []vaultindex.ItemMeta{{ID: "i1", Title: "GitLab", VaultID: "v1", VaultName: "Personal", Category: "LOGIN"}},
		ItemFullJSONs: map[string][]byte{"i1": item1},
	}); err != nil {
		t.Fatalf("PutSnapshot 2: %v", err)
	}

	cfg.MaxEntries = 256
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveTo unrelated: %v", err)
	}
	st2, err := client.ReloadConfig()
	if err != nil {
		t.Fatalf("ReloadConfig unrelated: %v", err)
	}
	if st2.Snapshot == nil || !st2.Snapshot.Active || st2.Snapshot.KeepOnLock {
		t.Fatalf("unrelated reload must not overwrite CLI keep_on_lock=false, got %+v", st2.Snapshot)
	}
}

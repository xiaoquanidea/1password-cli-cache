package cache

import (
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

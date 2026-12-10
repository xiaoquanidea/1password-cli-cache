package main

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/xiaoquanidea/1password-cli-cache/internal/vaultindex"
)

func TestStreamJSONObjectsConcatenatedAndArray(t *testing.T) {
	t.Run("concatenated objects", func(t *testing.T) {
		in := "  \n{\"id\":\"a\",\"title\":\"One\"}\n{\"id\":\"b\",\"title\":\"Two\"}{\"id\":\"c\",\"title\":\"Three\"}\n"
		var ids []string
		err := streamJSONObjects(strings.NewReader(in), func(raw json.RawMessage) {
			var obj struct {
				ID string `json:"id"`
			}
			if uerr := json.Unmarshal(raw, &obj); uerr != nil {
				t.Errorf("unmarshal object: %v", uerr)
				return
			}
			ids = append(ids, obj.ID)
		})
		if err != nil {
			t.Fatalf("streamJSONObjects error: %v", err)
		}
		if strings.Join(ids, ",") != "a,b,c" {
			t.Fatalf("got ids %v, want [a b c]", ids)
		}
	})

	t.Run("json array", func(t *testing.T) {
		in := "\n  [{\"id\":\"x\"}, {\"id\":\"y\"}]\n"
		var ids []string
		err := streamJSONObjects(strings.NewReader(in), func(raw json.RawMessage) {
			var obj struct {
				ID string `json:"id"`
			}
			if uerr := json.Unmarshal(raw, &obj); uerr != nil {
				t.Errorf("unmarshal object: %v", uerr)
				return
			}
			ids = append(ids, obj.ID)
		})
		if err != nil {
			t.Fatalf("streamJSONObjects error: %v", err)
		}
		if strings.Join(ids, ",") != "x,y" {
			t.Fatalf("got ids %v, want [x y]", ids)
		}
	})

	t.Run("empty input", func(t *testing.T) {
		called := 0
		if err := streamJSONObjects(strings.NewReader("   \n\t "), func(json.RawMessage) {
			called++
		}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if called != 0 {
			t.Fatalf("expected 0 callbacks, got %d", called)
		}
	})

	t.Run("large object exceeds 64KB", func(t *testing.T) {
		big := strings.Repeat("x", 128*1024)
		in := `{"id":"big","notes":"` + big + `"}`
		var gotID string
		if err := streamJSONObjects(strings.NewReader(in), func(raw json.RawMessage) {
			var obj struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(raw, &obj)
			gotID = obj.ID
		}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gotID != "big" {
			t.Fatalf("got id %q, want big", gotID)
		}
	})

	t.Run("incremental streaming before EOF", func(t *testing.T) {
		pr, pw := io.Pipe()
		gotFirst := make(chan string, 2)
		done := make(chan error, 1)

		go func() {
			done <- streamJSONObjects(pr, func(raw json.RawMessage) {
				var obj struct {
					ID string `json:"id"`
				}
				_ = json.Unmarshal(raw, &obj)
				gotFirst <- obj.ID
			})
		}()

		if _, err := pw.Write([]byte("{\"id\":\"first\"}\n")); err != nil {
			t.Fatalf("write first: %v", err)
		}
		select {
		case id := <-gotFirst:
			if id != "first" {
				t.Fatalf("got %q, want first", id)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for streamed first object before EOF")
		}

		if _, err := pw.Write([]byte("{\"id\":\"second\"}\n")); err != nil {
			t.Fatalf("write second: %v", err)
		}
		_ = pw.Close()

		select {
		case id := <-gotFirst:
			if id != "second" {
				t.Fatalf("got %q, want second", id)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for streamed second object")
		}
		if err := <-done; err != nil {
			t.Fatalf("streamJSONObjects returned error: %v", err)
		}
	})
}

func TestComputePreauthBatchSize(t *testing.T) {
	cases := []struct {
		total   int
		workers int
		want    int
	}{
		{total: 1, workers: 6, want: 1},
		{total: 3, workers: 3, want: 3},
		{total: 12, workers: 6, want: 4},
		{total: 50, workers: 6, want: 9},
		{total: 187, workers: 6, want: 20},
		{total: 500, workers: 6, want: 20},
	}
	for _, tc := range cases {
		if got := computePreauthBatchSize(tc.total, tc.workers); got != tc.want {
			t.Errorf("computePreauthBatchSize(%d, %d) = %d, want %d", tc.total, tc.workers, got, tc.want)
		}
	}
}

func TestDiffIncrementalPreauth(t *testing.T) {
	prev := &vaultindex.SnapshotMeta{
		Active:       true,
		Scope:        "work",
		VaultFilter:  "",
		TagsFilter:   []string{"dev"},
		AccountScope: "acct-1",
		Items: []vaultindex.SnapshotItemFingerprint{
			{ID: "same", VaultID: "v1", Title: "Same", Category: "LOGIN", Version: 3, UpdatedAt: "2026-12-10T10:00:00Z"},
			{ID: "edited", VaultID: "v1", Title: "Edited", Category: "LOGIN", Version: 1, UpdatedAt: "2026-12-10T10:00:00Z"},
			{ID: "deleted", VaultID: "v1", Title: "Gone", Category: "LOGIN", Version: 1, UpdatedAt: "2026-12-10T10:00:00Z"},
			{ID: "noversion", VaultID: "v1", Title: "NoVer", Category: "LOGIN", Version: 0, UpdatedAt: ""},
		},
	}

	summaries := []vaultindex.ItemMeta{
		{ID: "same", VaultID: "v1", Title: "Same", Category: "LOGIN", Version: 3, UpdatedAt: "2026-12-10T10:00:00Z"},
		{ID: "edited", VaultID: "v1", Title: "Edited", Category: "LOGIN", Version: 2, UpdatedAt: "2026-12-10T12:00:00Z"},
		{ID: "added", VaultID: "v1", Title: "Added", Category: "API_CREDENTIAL", Version: 1, UpdatedAt: "2026-12-10T12:05:00Z"},
		{ID: "noversion", VaultID: "v1", Title: "NoVer", Category: "LOGIN", Version: 0, UpdatedAt: ""},
	}

	reuse, toFetch := diffIncrementalPreauth(summaries, prev, "work", "", []string{"DEV"}, "acct-1")
	if len(reuse) != 1 || reuse[0] != "same" {
		t.Fatalf("expected reuse=[same], got %v", reuse)
	}
	if len(toFetch) != 3 {
		t.Fatalf("expected 3 items to fetch (edited, added, noversion), got %d: %+v", len(toFetch), toFetch)
	}

	// Scope mismatch must fall back to full fetch.
	reuse2, toFetch2 := diffIncrementalPreauth(summaries, prev, "dev", "", []string{"dev"}, "acct-1")
	if len(reuse2) != 0 || len(toFetch2) != len(summaries) {
		t.Fatalf("scope mismatch should fetch all; reuse=%v fetch=%d", reuse2, len(toFetch2))
	}
}

func TestFriendlyOpError(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   "[ERROR] 2026/12/10 20:26:04 authorization prompt dismissed, please try again",
			want: "已取消指纹授权",
		},
		{
			in:   "[ERROR] 2026/12/10 20:26:04 cannot connect to 1Password app: connection refused",
			want: "未连接到 1Password 桌面端，请确认 1Password 已打开并开启 CLI 集成",
		},
		{
			in:   "[ERROR] 2026/12/10 20:26:04 account is not signed in",
			want: "请先在 1Password 桌面端解锁登录",
		},
		{
			in:   "[ERROR] 2026/12/10 20:26:04 context deadline exceeded",
			want: "等待指纹授权超时，请重试",
		},
		{
			in:   "[ERROR] 2026/12/10 20:26:04 some unknown vault error",
			want: "some unknown vault error",
		},
	}
	for _, tc := range cases {
		if got := friendlyOpError(tc.in); got != tc.want {
			t.Errorf("friendlyOpError(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

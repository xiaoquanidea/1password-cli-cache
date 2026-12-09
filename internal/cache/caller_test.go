package cache

import "testing"

func TestExtractSafeScriptLabel(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"python script", []string{"/opt/homebrew/bin/Python", "-u", "drive.py", "grok", "--secret=123"}, "drive.py"},
		{"python full path script", []string{"Python", "/Users/alice/scripts/sync_gitlab.py", "--verbose"}, "sync_gitlab.py"},
		{"python module", []string{"Python", "-B", "-m", "tests.integration.media.fresh_batch", "run"}, "fresh_batch"},
		{"python inline -c must not leak", []string{"python3", "-c", "import os; print('secret')"}, ""},
		{"node script", []string{"node", "/app/bin/worker.mjs"}, "worker.mjs"},
		{"mcp bin", []string{"python", "/Users/alice/.cache/uv/bin/mcp-server-fetch"}, "mcp-server-fetch"},
		{"bare interpreter", []string{"Python"}, ""},
	}
	for _, tc := range cases {
		if got := extractSafeScriptLabel(tc.args); got != tc.want {
			t.Errorf("%s: extractSafeScriptLabel(%v) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

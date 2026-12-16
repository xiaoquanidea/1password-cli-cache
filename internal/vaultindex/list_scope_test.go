package vaultindex

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFilteredItemListWithPartialStep3AndGranularDelete(t *testing.T) {
	loginMeta := ItemMeta{
		ID:          "it-login",
		Title:       "GitLab",
		VaultID:     "v1",
		VaultName:   "Personal",
		Category:    "LOGIN",
		SummaryJSON: json.RawMessage(`{"id":"it-login","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN"}`),
	}
	failedLoginMeta := ItemMeta{
		ID:          "it-failed",
		Title:       "BrokenLogin",
		VaultID:     "v1",
		VaultName:   "Personal",
		Category:    "LOGIN",
		SummaryJSON: json.RawMessage(`{"id":"it-failed","title":"BrokenLogin","vault":{"id":"v1","name":"Personal"},"category":"LOGIN"}`),
	}
	sshMeta := ItemMeta{
		ID:          "it-ssh",
		Title:       "Work SSH Key",
		VaultID:     "v2",
		VaultName:   "Work",
		Category:    "SSH_KEY",
		SummaryJSON: json.RawMessage(`{"id":"it-ssh","title":"Work SSH Key","vault":{"id":"v2","name":"Work"},"category":"SSH_KEY"}`),
	}

	idx := &IndexState{
		Categories: PresetCategories(ScopeWork),
		Vaults: []Vault{
			{ID: "v1", Name: "Personal"},
			{ID: "v2", Name: "Work"},
		},
		WhoamiRaw:   json.RawMessage(`{"url":"https://my.1password.com","email":"alice@example.com","user_uuid":"u-1","account_uuid":"acc-1"}`),
		AccountsRaw: json.RawMessage(`[{"url":"https://my.1password.com","email":"alice@example.com","user_uuid":"u-1","account_uuid":"acc-1","shorthand":"my"},{"url":"https://work.1password.com","email":"alice@work.com","user_uuid":"u-2","account_uuid":"acc-2","shorthand":"work"}]`),
		// Step-3 succeeded for loginMeta and sshMeta, FAILED for failedLoginMeta:
		Items:     []ItemMeta{loginMeta, sshMeta},
		ListItems: []ItemMeta{loginMeta, failedLoginMeta, sshMeta},
	}

	decrypt := func(id string) ([]byte, error) {
		if id == "it-login" {
			return []byte(`{"id":"it-login","title":"GitLab","category":"LOGIN","fields":[{"id":"password","type":"CONCEALED","label":"password","value":"s3cr3t"}]}`), nil
		}
		return nil, nil
	}

	// 1. Even though 1 Login failed Step-3 item get, `op item list --categories "SSH Key" --format json` MUST HIT!
	res := idx.Resolve(QueryInput{Args: []string{"item", "list", "--categories", "SSH Key", "--format", "json"}}, decrypt)
	if !res.Matched {
		t.Fatalf("expected SSH Key item list hit despite Step-3 failure on unrelated Login, miss=%q", res.MissReason)
	}
	if !strings.Contains(string(res.Output), "Work SSH Key") || strings.Contains(string(res.Output), "GitLab") {
		t.Fatalf("unexpected SSH Key list output: %s", string(res.Output))
	}

	// 2. Smart AccountScope matching: explicit --account matching Whoami shorthand/UUID/email hits,
	// while a DIFFERENT account in AccountsRaw ("work") MUST MISS!
	resSame := idx.Resolve(QueryInput{
		Args:         []string{"item", "list", "--categories", "SSH Key", "--format", "json"},
		AccountScope: AccountScopeKey([]string{"--account", "my"}, nil),
	}, decrypt)
	if !resSame.Matched {
		t.Fatalf("expected same-account shorthand 'my' to hit, miss=%q", resSame.MissReason)
	}
	resOther := idx.Resolve(QueryInput{
		Args:         []string{"item", "list", "--categories", "SSH Key", "--format", "json"},
		AccountScope: AccountScopeKey([]string{"--account", "work"}, nil),
	}, decrypt)
	if resOther.Matched || resOther.MissReason != "account_scope_mismatch" {
		t.Fatalf("expected different account 'work' to miss with account_scope_mismatch, got matched=%v reason=%q", resOther.Matched, resOther.MissReason)
	}

	// 3. OP_VAULT DefaultVault scopes `op item list` accurately, and unknown --vault misses.
	resVault := idx.Resolve(QueryInput{
		Args:         []string{"item", "list", "--format", "json"},
		DefaultVault: "Work",
	}, decrypt)
	if !resVault.Matched || !strings.Contains(string(resVault.Output), "Work SSH Key") || strings.Contains(string(resVault.Output), "GitLab") {
		t.Fatalf("expected DefaultVault=Work to return only Work items, got matched=%v out=%s", resVault.Matched, string(resVault.Output))
	}
	resUnknownVault := idx.Resolve(QueryInput{
		Args: []string{"item", "list", "--vault", "NoSuchVault", "--format", "json"},
	}, decrypt)
	if resUnknownVault.Matched || resUnknownVault.MissReason != "unknown_vault" {
		t.Fatalf("expected unknown vault to miss, got matched=%v reason=%q", resUnknownVault.Matched, resUnknownVault.MissReason)
	}

	// 4. --reveal=false MUST NOT reveal concealed passwords, and --include-archive=false MUST still hit!
	resConcealed := idx.Resolve(QueryInput{
		Args: []string{"item", "get", "GitLab", "--fields", "label=password", "--reveal=false"},
	}, decrypt)
	if !resConcealed.Matched || strings.Contains(string(resConcealed.Output), "s3cr3t") {
		t.Fatalf("--reveal=false must conceal password, got matched=%v out=%q", resConcealed.Matched, string(resConcealed.Output))
	}
	resArchFalse := idx.Resolve(QueryInput{
		Args: []string{"item", "list", "--include-archive=false", "--categories", "SSH Key", "--format", "json"},
	}, decrypt)
	if !resArchFalse.Matched {
		t.Fatalf("--include-archive=false should hit snapshot, miss=%q", resArchFalse.MissReason)
	}

	// 5. Granular MissingScopes after delete-index of a Login in Personal:
	//    - unfiltered `op item list` -> MISS
	//    - `--categories Login` -> MISS
	//    - `--categories "SSH Key"` -> HIT!
	//    - `--vault Work` -> HIT!
	idx.MissingScopes = []IncompleteScope{{VaultID: "v1", VaultName: "Personal", Category: "LOGIN"}}
	if r := idx.Resolve(QueryInput{Args: []string{"item", "list", "--format", "json"}}, decrypt); r.Matched {
		t.Fatal("unfiltered item list must miss when Personal/LOGIN is missing")
	}
	if r := idx.Resolve(QueryInput{Args: []string{"item", "list", "--categories", "Login", "--format", "json"}}, decrypt); r.Matched {
		t.Fatal("Login item list must miss when Personal/LOGIN is missing")
	}
	if r := idx.Resolve(QueryInput{Args: []string{"item", "list", "--categories", "SSH Key", "--format", "json"}}, decrypt); !r.Matched {
		t.Fatalf("SSH Key item list must STILL HIT when only Personal/LOGIN is missing, miss=%q", r.MissReason)
	}
	if r := idx.Resolve(QueryInput{Args: []string{"item", "list", "--vault", "Work", "--format", "json"}}, decrypt); !r.Matched {
		t.Fatalf("Work vault item list must STILL HIT when only Personal/LOGIN is missing, miss=%q", r.MissReason)
	}

	// 6. AccountScopeKey hashes secret session/token values instead of storing plaintext.
	tokScope := AccountScopeKey([]string{"--session", "super-secret-session"}, []string{"OP_SERVICE_ACCOUNT_TOKEN=ops_secret_123"})
	if strings.Contains(tokScope, "super-secret-session") || strings.Contains(tokScope, "ops_secret_123") {
		t.Fatalf("AccountScopeKey leaked raw secret token: %q", tokScope)
	}
}

func TestDottedTopLevelFieldAndEncodingFlag(t *testing.T) {
	itemMeta := ItemMeta{
		ID:          "it-dot",
		Title:       "ServiceConfig",
		VaultID:     "v1",
		VaultName:   "Personal",
		Category:    "LOGIN",
		SummaryJSON: json.RawMessage(`{"id":"it-dot","title":"ServiceConfig","vault":{"id":"v1","name":"Personal"},"category":"LOGIN"}`),
	}
	idx := &IndexState{
		Categories: PresetCategories(ScopeWork),
		Vaults:     []Vault{{ID: "v1", Name: "Personal"}},
		Items:      []ItemMeta{itemMeta},
		ListItems:  []ItemMeta{itemMeta},
	}
	decrypt := func(id string) ([]byte, error) {
		return []byte(`{
			"id":"it-dot",
			"title":"ServiceConfig",
			"category":"LOGIN",
			"fields":[
				{"id":"f1","type":"STRING","label":"api.key","value":"top-level-dotted-val"},
				{"id":"f2","type":"STRING","label":"token","value":"sec-token-val","section":{"id":"s1","label":"prod"}}
			]
		}`), nil
	}

	// 1. Dotted top-level field name (`--fields api.key`) MUST hit snapshot!
	resDot := idx.Resolve(QueryInput{
		Args: []string{"item", "get", "ServiceConfig", "--fields", "api.key"},
	}, decrypt)
	if !resDot.Matched || strings.TrimSpace(string(resDot.Output)) != "top-level-dotted-val" {
		t.Fatalf("expected dotted top-level field hit, got matched=%v miss=%q out=%q", resDot.Matched, resDot.MissReason, string(resDot.Output))
	}

	// 2. Sectioned field (`--fields prod.token`) still works as expected.
	resSec := idx.Resolve(QueryInput{
		Args: []string{"item", "get", "ServiceConfig", "--fields", "prod.token"},
	}, decrypt)
	if !resSec.Matched || strings.TrimSpace(string(resSec.Output)) != "sec-token-val" {
		t.Fatalf("expected sectioned field hit, got matched=%v miss=%q out=%q", resSec.Matched, resSec.MissReason, string(resSec.Output))
	}

	// 3. Explicit `--encoding utf-8` / `--encoding=utf8` hits snapshot; non-UTF-8 encoding misses safely.
	for _, encArgs := range [][]string{
		{"item", "get", "ServiceConfig", "--fields", "api.key", "--encoding", "utf-8"},
		{"item", "get", "ServiceConfig", "--fields", "api.key", "--encoding=UTF8"},
	} {
		r := idx.Resolve(QueryInput{Args: encArgs}, decrypt)
		if !r.Matched || strings.TrimSpace(string(r.Output)) != "top-level-dotted-val" {
			t.Fatalf("expected utf-8 encoding %v to hit, got matched=%v miss=%q", encArgs, r.Matched, r.MissReason)
		}
	}
	for _, badEncArgs := range [][]string{
		{"item", "get", "ServiceConfig", "--fields", "api.key", "--encoding", "latin1"},
		{"item", "get", "ServiceConfig", "--fields", "api.key", "--encoding="},
	} {
		resBad := idx.Resolve(QueryInput{Args: badEncArgs}, decrypt)
		if resBad.Matched || resBad.MissReason != "unsupported_command_or_flag" {
			t.Fatalf("expected non-utf-8/empty encoding %v to miss safely, got matched=%v miss=%q", badEncArgs, resBad.Matched, resBad.MissReason)
		}
	}
}

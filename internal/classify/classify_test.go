package classify

import "testing"

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  []string
		want Action
	}{
		{"empty", nil, nil, ActionPassthrough},
		{"help flag", []string{"item", "get", "foo", "--help"}, nil, ActionPassthrough},
		{"help on mutate does not clear", []string{"item", "delete", "--help"}, nil, ActionPassthrough},
		{"version flag", []string{"--version"}, nil, ActionPassthrough},
		{"debug flag on read", []string{"item", "get", "foo", "--debug"}, nil, ActionPassthrough},
		{"OP_DEBUG=true on read", []string{"item", "get", "foo"}, []string{"OP_DEBUG=true"}, ActionPassthrough},
		{"op cache false flag", []string{"item", "get", "foo", "--cache=false"}, nil, ActionPassthrough},
		{"op cache FALSE uppercase", []string{"item", "get", "foo", "--cache=FALSE"}, nil, ActionPassthrough},
		{"OP_NO_CACHE", []string{"item", "get", "foo"}, []string{"OP_NO_CACHE=1"}, ActionPassthrough},
		{"OP_CACHE_DISABLE", []string{"read", "op://Private/App/pass"}, []string{"OP_CACHE_DISABLE=true"}, ActionPassthrough},
		{"OP_CACHE=false", []string{"read", "op://Private/App/pass"}, []string{"OP_CACHE=false"}, ActionPassthrough},

		{"item get basic", []string{"item", "get", "abc123", "--format", "json"}, nil, ActionCacheable},
		{"item get with global flags before subcmd", []string{"--account", "my", "--format", "json", "item", "get", "abc123"}, nil, ActionCacheable},
		{"item get fields", []string{"item", "get", "Netflix", "--fields", "label=username,label=password", "--reveal"}, nil, ActionCacheable},
		{"item get share-link passthrough", []string{"item", "get", "abc123", "--share-link"}, nil, ActionPassthrough},
		{"item get otp flag", []string{"item", "get", "Google", "--otp"}, nil, ActionPassthrough},
		{"item get otp field type", []string{"item", "get", "Google", "--fields", "type=otp"}, nil, ActionPassthrough},
		{"item get otp field short", []string{"item", "get", "Google", "--fields", "otp"}, nil, ActionPassthrough},
		{"item get otp field chinese", []string{"item", "get", "Google", "--fields", "label=验证码"}, nil, ActionPassthrough},
		{"item get stdin dash", []string{"item", "get", "-"}, nil, ActionPassthrough},
		{"item get stdin implicit", []string{"item", "get", "--format", "json"}, nil, ActionPassthrough},
		{"item list", []string{"item", "list", "--format", "json"}, nil, ActionCacheable},
		{"item ls alias", []string{"item", "ls", "--format", "json"}, nil, ActionCacheable},
		{"item list with categories", []string{"item", "list", "--categories", "Login", "--vault", "Private"}, nil, ActionCacheable},

		{"read basic", []string{"read", "op://Private/GitLab/password"}, nil, ActionCacheable},
		{"read no newline", []string{"read", "-n", "op://Private/GitLab/password"}, nil, ActionCacheable},
		{"read combined -nf", []string{"read", "-nf", "op://Private/GitLab/password"}, nil, ActionCacheable},
		{"read combined -no passthrough", []string{"read", "-no", "/tmp/x", "op://Private/GitLab/password"}, nil, ActionPassthrough},
		{"read otp attr", []string{"read", "op://Private/GitLab/one-time password?attribute=otp"}, nil, ActionPassthrough},
		{"read otp url-encoded", []string{"read", "op://Private/GitLab/one-time%20password?attribute%3Dotp"}, nil, ActionPassthrough},
		{"read otp chinese", []string{"read", "op://Private/GitLab/动态码"}, nil, ActionPassthrough},
		{"read out-file", []string{"read", "-o", "/tmp/x", "op://Private/GitLab/key"}, nil, ActionPassthrough},
		{"read out-file eq", []string{"read", "--out-file=/tmp/x", "op://Private/GitLab/key"}, nil, ActionPassthrough},

		{"vault list", []string{"vault", "list", "--format", "json"}, nil, ActionCacheable},
		{"vault ls alias", []string{"vault", "ls"}, nil, ActionCacheable},
		{"vault get", []string{"vault", "get", "Private"}, nil, ActionCacheable},
		{"account list", []string{"account", "list"}, nil, ActionCacheable},
		{"account get no args", []string{"account", "get"}, nil, ActionCacheable},
		{"user get --me", []string{"user", "get", "--me"}, nil, ActionCacheable},
		{"whoami", []string{"whoami"}, nil, ActionCacheable},

		{"run passthrough", []string{"run", "--", "env"}, nil, ActionPassthrough},
		{"inject passthrough", []string{"inject", "-i", "in.tpl"}, nil, ActionPassthrough},
		{"plugin run passthrough", []string{"plugin", "run", "--", "aws", "sts", "get-caller-identity"}, nil, ActionPassthrough},
		{"service-account ratelimit passthrough", []string{"service-account", "ratelimit"}, nil, ActionPassthrough},
		{"document get passthrough", []string{"document", "get", "mydoc"}, nil, ActionPassthrough},
		{"environment list passthrough", []string{"environment", "list"}, nil, ActionPassthrough},
		{"environment ls passthrough", []string{"environment", "ls"}, nil, ActionPassthrough},
		{"environment get passthrough", []string{"environment", "get", "Staging"}, nil, ActionPassthrough},
		{"environment read passthrough", []string{"environment", "read", "Staging"}, nil, ActionPassthrough},
		{"environment secret list passthrough", []string{"environment", "secret", "list", "Staging", "--format=dotenv", "--reveal"}, nil, ActionPassthrough},
		{"environment secret ls passthrough", []string{"environment", "secret", "ls", "Staging"}, nil, ActionPassthrough},
		{"environment secret get passthrough", []string{"environment", "secret", "get", "API_KEY", "--environment", "Staging", "--reveal"}, nil, ActionPassthrough},
		{"environment secret flag before subcmd get", []string{"environment", "secret", "--environment", "Staging", "get", "API_KEY"}, nil, ActionPassthrough},
		{"environment secret eq flag before subcmd list", []string{"environment", "secret", "--environment=Staging", "list"}, nil, ActionPassthrough},
		{"environment secret global flag before subcmd list", []string{"environment", "secret", "--format", "json", "list", "Staging"}, nil, ActionPassthrough},
		{"environment secret reveal before list", []string{"environment", "secret", "--reveal", "list", "Staging"}, nil, ActionPassthrough},
		{"environment secret format and reveal before list", []string{"environment", "secret", "--format=dotenv", "--reveal", "list", "Staging"}, nil, ActionPassthrough},
		{"environment secret reveal before get", []string{"environment", "secret", "--reveal", "get", "API_KEY", "--environment", "Staging"}, nil, ActionPassthrough},
		{"environment secret env and reveal before get", []string{"environment", "secret", "--environment", "Staging", "--reveal", "get", "API_KEY"}, nil, ActionPassthrough},
		{"environment secret reveal before delete must mutate", []string{"environment", "secret", "--reveal", "delete", "API_KEY", "--environment", "Staging"}, nil, ActionMutate},
		{"environment secret env named list and reveal before delete must mutate", []string{"environment", "secret", "--environment", "list", "--reveal", "delete", "API_KEY"}, nil, ActionMutate},
		{"environment secret eq env before delete must mutate", []string{"environment", "secret", "--environment=Staging", "delete", "API_KEY"}, nil, ActionMutate},
		{"environment secret list with OP_NO_CACHE passthrough", []string{"environment", "secret", "list", "Staging"}, []string{"OP_NO_CACHE=1"}, ActionPassthrough},
		{"environment secret delete with OP_NO_CACHE mutate", []string{"environment", "secret", "delete", "API_KEY", "--environment", "Staging"}, []string{"OP_NO_CACHE=1"}, ActionMutate},
		{"environment secret env named list before delete must mutate", []string{"environment", "secret", "--environment", "list", "delete", "API_KEY"}, nil, ActionMutate},
		{"environment secret create mutate", []string{"environment", "secret", "create", "--environment", "Staging", "--name", "API_KEY", "--value", "secret"}, nil, ActionMutate},
		{"environment secret edit mutate", []string{"environment", "secret", "edit", "API_KEY", "--environment", "Staging"}, nil, ActionMutate},
		{"environment secret delete mutate", []string{"environment", "secret", "delete", "API_KEY", "--environment", "Staging"}, nil, ActionMutate},
		{"environment create mutate", []string{"environment", "create", "Staging"}, nil, ActionMutate},
		{"environment edit mutate", []string{"environment", "edit", "Staging", "--name", "Prod"}, nil, ActionMutate},
		{"environment delete mutate", []string{"environment", "delete", "Staging"}, nil, ActionMutate},
		{"vault user list passthrough", []string{"vault", "user", "list", "Private"}, nil, ActionPassthrough},
		{"vault user unknown flag value list before revoke must mutate", []string{"vault", "user", "--unknown-flag", "list", "revoke", "--vault", "Private", "--user", "alice"}, nil, ActionMutate},
		{"run --environment passthrough", []string{"run", "--environment", "env123", "--", "env"}, nil, ActionPassthrough},
		{"inject --strict passthrough", []string{"inject", "--strict", "--no-warning", "-i", "in.tpl"}, nil, ActionPassthrough},

		{"signin mutate", []string{"signin", "--account", "work"}, nil, ActionMutate},
		{"signout mutate", []string{"signout"}, nil, ActionMutate},
		{"provisioning configure mutate", []string{"provisioning", "configure"}, nil, ActionMutate},
		{"user provision mutate", []string{"user", "provision", "--name", "Alice", "--email", "alice@example.com"}, nil, ActionMutate},
		{"user suspend mutate", []string{"user", "suspend", "alice"}, nil, ActionMutate},
		{"user reactivate mutate", []string{"user", "reactivate", "alice"}, nil, ActionMutate},
		{"user delete mutate", []string{"user", "delete", "alice"}, nil, ActionMutate},
		{"vault edit mutate", []string{"vault", "edit", "Private", "--name", "Work"}, nil, ActionMutate},
		{"connect token create mutate", []string{"connect", "token", "create", "ci-token", "--server", "prod", "--vault", "Private"}, nil, ActionMutate},
		{"item edit mutate", []string{"item", "edit", "foo", "password=bar"}, nil, ActionMutate},
		{"item edit mutate even with OP_NO_CACHE", []string{"item", "edit", "foo", "password=bar"}, []string{"OP_NO_CACHE=1"}, ActionMutate},
		{"item delete mutate even with --debug", []string{"item", "delete", "foo", "--debug"}, nil, ActionMutate},
		{"item create mutate", []string{"item", "create", "--category=login"}, nil, ActionMutate},
		{"vault delete mutate", []string{"vault", "delete", "temp"}, nil, ActionMutate},

		// Future-proofing: unknown commands and unknown flags pass through safely;
		// unknown management subcommands conservatively clear cache.
		{"future top-level command", []string{"passkey", "list"}, nil, ActionPassthrough},
		{"future unknown global flag", []string{"--new-global-flag", "val", "item", "get", "foo"}, nil, ActionPassthrough},
		{"future unknown flag on item get", []string{"item", "get", "foo", "--future-flag"}, nil, ActionPassthrough},
		{"future unknown value flag on read", []string{"read", "--future-out", "/tmp/x", "op://Private/App/pass"}, nil, ActionPassthrough},
		{"future unknown management subcommand", []string{"item", "rotate", "foo"}, nil, ActionMutate},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify(tc.args, tc.env)
			if got != tc.want {
				t.Fatalf("Classify(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}

func TestTieredListClassification(t *testing.T) {
	if !Analyze([]string{"item", "list"}, nil).IsList {
		t.Fatal("item list should be IsList=true")
	}
	if !Analyze([]string{"item", "ls"}, nil).IsList {
		t.Fatal("item ls should be IsList=true")
	}
	if !Analyze([]string{"whoami"}, nil).IsList {
		t.Fatal("whoami should be IsList=true")
	}
	if Analyze([]string{"item", "get", "abc"}, nil).IsList {
		t.Fatal("item get should be IsList=false")
	}
	if Analyze([]string{"read", "op://Personal/App/pass"}, nil).IsList {
		t.Fatal("op read should be IsList=false")
	}
	dVault := Analyze([]string{"item", "list", "--vault", "BlueIce-Dev"}, nil)
	if dVault.Action != ActionCacheable || dVault.TargetHint != "vault: BlueIce-Dev" {
		t.Fatalf("expected item list --vault target hint, got action=%v hint=%q", dVault.Action, dVault.TargetHint)
	}
	dVaultEq := Analyze([]string{"item", "list", "--vault=Personal"}, nil)
	if dVaultEq.TargetHint != "vault: Personal" {
		t.Fatalf("expected item list --vault= target hint, got %q", dVaultEq.TargetHint)
	}
}

func TestContainsOTPOutput(t *testing.T) {
	if !ContainsOTPOutput("item get", []byte(`{"fields":[{"type":"OTP","totp":"123456"}]}`)) {
		t.Fatal("expected JSON OTP field to be detected")
	}
	if !ContainsOTPOutput("read", []byte("otpauth://totp/Example:alice?secret=JBSWY3DPEHPK3PXP")) {
		t.Fatal("expected otpauth URI to be detected")
	}
	if ContainsOTPOutput("item get", []byte(`{"fields":[{"type":"CONCEALED","value":"hunter2"}]}`)) {
		t.Fatal("normal password JSON should not trigger OTP filter")
	}
}

func TestCacheKeyIsolation(t *testing.T) {
	k1 := CacheKey([]string{"item", "get", "foo"}, []string{"OP_ACCOUNT=a", "HOME=/Users/a"}, "/opt/homebrew/Caskroom/1password-cli/2.43.0/op")
	k2 := CacheKey([]string{"item", "get", "foo"}, []string{"OP_ACCOUNT=b", "HOME=/Users/a"}, "/opt/homebrew/Caskroom/1password-cli/2.43.0/op")
	k3 := CacheKey([]string{"item", "get", "foo"}, []string{"OP_ACCOUNT=a", "HOME=/Users/a", "OP_CACHE_DEBUG=1"}, "/opt/homebrew/Caskroom/1password-cli/2.43.0/op")
	k3b := CacheKey([]string{"item", "get", "foo"}, []string{"OP_ACCOUNT=a", "HOME=/Users/a", "OP_CACHE_ALLOW_MISS_FALLBACK=1"}, "/opt/homebrew/Caskroom/1password-cli/2.43.0/op")
	if k1 != k3b {
		t.Fatalf("OP_CACHE_ALLOW_MISS_FALLBACK must not split cache keys: %q vs %q", k1, k3b)
	}
	k4 := CacheKey([]string{"item", "get", "foo"}, []string{"OP_ACCOUNT=a", "HOME=/Users/a"}, "/opt/homebrew/Caskroom/1password-cli/2.44.0/op")
	k5 := CacheKey([]string{"item", "get", "foo"}, []string{"OP_ACCOUNT=a", "HOME=/Users/b"}, "/opt/homebrew/Caskroom/1password-cli/2.43.0/op")

	if k1 == k2 {
		t.Fatal("different OP_ACCOUNT must produce different cache keys")
	}
	if k1 != k3 {
		t.Fatal("wrapper-only env vars should not change cache key")
	}
	if k1 == k4 {
		t.Fatal("different real op binary path (version upgrade) must produce different cache keys")
	}
	if k1 == k5 {
		t.Fatal("different HOME must produce different cache keys")
	}
}

func TestSummaryNeverLeaksUnknownFlagArgs(t *testing.T) {
	s := Summary([]string{"--unknown-flag", "super-secret-value", "item", "get", "foo"})
	if s != "op" {
		t.Fatalf("Summary leaked unknown flag arg: got %q", s)
	}
	envSummary := Summary([]string{"environment", "secret", "get", "SUPER_SECRET_KEY", "--environment", "ProdEnv", "--reveal"})
	if envSummary != "op environment secret" {
		t.Fatalf("Summary for environment secret should be non-sensitive, got %q", envSummary)
	}
}

func TestSurgicalMutationAndBypassClassification(t *testing.T) {
	// Single-item edit extracts target + vault and NEVER captures password=secret assignments
	dEdit := Analyze([]string{"item", "edit", "--vault", "Work", "HGJ-LDAP", "password=super-secret"}, []string{"OP_NO_CACHE=1"})
	if dEdit.Action != ActionMutate || dEdit.MutateKind != "item_edit" || dEdit.MutateTarget != "HGJ-LDAP" || dEdit.MutateVault != "Work" {
		t.Fatalf("unexpected item edit decision: %+v", dEdit)
	}

	// item create preserves existing snapshot
	dCreate := Analyze([]string{"item", "create", "--category=login", "--vault=Personal", "--title=NewApp", "password=xyz"}, nil)
	if dCreate.Action != ActionMutate || dCreate.MutateKind != "item_create" || dCreate.MutateVault != "Personal" {
		t.Fatalf("unexpected item create decision: %+v", dCreate)
	}

	// Single-item delete extracts target
	dDel := Analyze([]string{"item", "delete", "abc123", "--archive"}, nil)
	if dDel.Action != ActionMutate || dDel.MutateKind != "item_delete" || dDel.MutateTarget != "abc123" {
		t.Fatalf("unexpected item delete decision: %+v", dDel)
	}

	// Batch/stdin delete falls back conservatively to full clear
	dStdin := Analyze([]string{"item", "delete", "-"}, nil)
	if dStdin.Action != ActionMutate || dStdin.MutateKind != "full" {
		t.Fatalf("stdin delete must fall back to full clear: %+v", dStdin)
	}
	dMulti := Analyze([]string{"item", "delete", "id1", "id2"}, nil)
	if dMulti.Action != ActionMutate || dMulti.MutateKind != "full" {
		t.Fatalf("multi-target delete must fall back to full clear: %+v", dMulti)
	}

	// Global vault mutation stays full
	dVault := Analyze([]string{"vault", "delete", "Temp"}, nil)
	if dVault.Action != ActionMutate || dVault.MutateKind != "full" {
		t.Fatalf("vault delete must stay full clear: %+v", dVault)
	}

	// Bypassed read extracts target + vault for stale-entry eviction
	dBypassGet := Analyze([]string{"item", "get", "HGJ-LDAP", "--vault", "Personal"}, []string{"OP_NO_CACHE=1"})
	if dBypassGet.Action != ActionPassthrough || !dBypassGet.BypassCache || dBypassGet.BypassTarget != "HGJ-LDAP" || dBypassGet.BypassVault != "Personal" {
		t.Fatalf("unexpected bypass item get decision: %+v", dBypassGet)
	}
	dBypassRead := Analyze([]string{"read", "op://Personal/HGJ-LDAP/password"}, []string{"OP_NO_CACHE=1"})
	if dBypassRead.Action != ActionPassthrough || !dBypassRead.BypassCache || dBypassRead.BypassTarget != "HGJ-LDAP" || dBypassRead.BypassVault != "Personal" {
		t.Fatalf("unexpected bypass op read decision: %+v", dBypassRead)
	}

	// Regression tests for official op 2.43.0 flags/syntax that previously triggered accidental full wipes:
	// 1. `op item create -` (piped stdin JSON template) must stay item_create, never full!
	dCreateStdin := Analyze([]string{"item", "create", "--vault", "Personal", "-"}, nil)
	if dCreateStdin.Action != ActionMutate || dCreateStdin.MutateKind != "item_create" || dCreateStdin.MutateVault != "Personal" {
		t.Fatalf("item create - must stay item_create, got %+v", dCreateStdin)
	}
	// 2. `op item edit` with `--reveal` and field-delete/type specs (`section.field[delete]`) must stay item_edit!
	dEditReveal := Analyze([]string{"item", "edit", "HGJ-LDAP", "--reveal", "section2.field5[delete]", "field1[password]"}, nil)
	if dEditReveal.Action != ActionMutate || dEditReveal.MutateKind != "item_edit" || dEditReveal.MutateTarget != "HGJ-LDAP" {
		t.Fatalf("item edit --reveal + field[delete] must stay item_edit, got %+v", dEditReveal)
	}
	// 3. `op item move` / `mv` with `--destination-vault` and `--reveal` must stay item_move!
	dMove := Analyze([]string{"item", "mv", "GitLab", "--current-vault", "Private", "--destination-vault", "Shared", "--reveal"}, nil)
	if dMove.Action != ActionMutate || dMove.MutateKind != "item_move" || dMove.MutateTarget != "GitLab" || dMove.MutateVault != "Private" {
		t.Fatalf("item mv --destination-vault must stay item_move, got %+v", dMove)
	}
	// 4. `op item rm` / `remove` aliases must stay surgical item_delete!
	dRm := Analyze([]string{"item", "rm", "OldKey", "--vault", "Personal"}, nil)
	if dRm.Action != ActionMutate || dRm.MutateKind != "item_delete" || dRm.MutateTarget != "OldKey" || dRm.MutateVault != "Personal" {
		t.Fatalf("item rm must stay item_delete, got %+v", dRm)
	}
	// 5. `op item share` and `--dry-run` on item edit/create never mutate secrets -> ActionPassthrough!
	dShare := Analyze([]string{"item", "share", "GitLab", "--expires-in", "1h", "--view-once"}, nil)
	if dShare.Action != ActionPassthrough {
		t.Fatalf("item share should be passthrough, got %+v", dShare)
	}
	dDryEdit := Analyze([]string{"item", "edit", "GitLab", "--dry-run", "password=preview"}, nil)
	if dDryEdit.Action != ActionPassthrough {
		t.Fatalf("item edit --dry-run should be passthrough, got %+v", dDryEdit)
	}
	// 6. `op document create/edit/delete` must only refresh list caches (`list_only`), never wipe passwords/SSH keys!
	dDocEdit := Analyze([]string{"document", "edit", "MyDoc", "file.pdf", "--vault", "Personal"}, nil)
	if dDocEdit.Action != ActionMutate || dDocEdit.MutateKind != "list_only" || dDocEdit.MutateVault != "Personal" {
		t.Fatalf("document edit must be list_only, got %+v", dDocEdit)
	}
	// 7. Mutating commands with OP_NO_CACHE=1 or --cache=false MUST propagate BypassCache=true
	// so wrapper invalidates stale entries WITHOUT writing through new secrets into RAM.
	dCreateNoCache := Analyze([]string{"item", "create", "--category", "Database", "--vault", "Personal", "--title", "Secret", "--format", "json"}, []string{"OP_NO_CACHE=1"})
	if dCreateNoCache.Action != ActionMutate || dCreateNoCache.MutateKind != "item_create" || !dCreateNoCache.BypassCache {
		t.Fatalf("OP_NO_CACHE=1 item create must set ActionMutate + BypassCache=true, got %+v", dCreateNoCache)
	}
	dEditCacheFalse := Analyze([]string{"item", "edit", "db1", "--cache=false", "--format", "json", "password=new"}, nil)
	if dEditCacheFalse.Action != ActionMutate || dEditCacheFalse.MutateKind != "item_edit" || dEditCacheFalse.MutateTarget != "db1" || !dEditCacheFalse.BypassCache {
		t.Fatalf("--cache=false item edit must set ActionMutate + BypassCache=true, got %+v", dEditCacheFalse)
	}

	// 8. op 2.44.0 / 2.45-beta mutating commands MUST classify as MutateKind="full".
	for _, tc := range []struct {
		name string
		args []string
		env  []string
	}{
		{"environment secret delete", []string{"environment", "secret", "delete", "API_KEY", "--environment", "Staging"}, nil},
		{"environment secret eq env delete", []string{"environment", "secret", "--environment=Staging", "delete", "API_KEY"}, []string{"OP_NO_CACHE=1"}},
		{"provisioning configure", []string{"provisioning", "configure"}, nil},
		{"user provision", []string{"user", "provision", "--name", "Alice", "--email", "alice@example.com"}, nil},
	} {
		d := Analyze(tc.args, tc.env)
		if d.Action != ActionMutate || d.MutateKind != "full" {
			t.Fatalf("%s must classify as ActionMutate/full, got %+v", tc.name, d)
		}
	}
}

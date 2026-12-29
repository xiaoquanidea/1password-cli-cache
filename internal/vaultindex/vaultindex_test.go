package vaultindex

import (
	"encoding/json"
	"strings"
	"testing"
)

func buildTestIndex(t *testing.T) (*IndexState, map[string][]byte) {
	t.Helper()

	vaultsJSON := []byte(`[{"id":"v1","name":"Personal"},{"id":"v2","name":"Work"}]`)
	vaults, err := ParseVaults(vaultsJSON)
	if err != nil {
		t.Fatalf("ParseVaults: %v", err)
	}

	listJSON := []byte(`[
		{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","tags":["dev/ci","infra"],"favorite":true},
		{"id":"i2","title":"Prod DB","vault":{"id":"v2","name":"Work"},"category":"DATABASE","tags":["ops"]},
		{"id":"i3","title":"Visa Card","vault":{"id":"v1","name":"Personal"},"category":"CREDIT_CARD","tags":["finance"]},
		{"id":"i4","title":"ICBC","vault":{"id":"v1","name":"Personal"},"category":"BANK_ACCOUNT"}
	]`)
	summaries, err := ParseItemSummaries(listJSON)
	if err != nil {
		t.Fatalf("ParseItemSummaries: %v", err)
	}
	if len(summaries) != 2 {
		t.Fatalf("expected Credit Card & Bank Account excluded, got %d items", len(summaries))
	}

	// Stream of concatenated JSON objects (real `op item get - --format json` format)
	streamJSON := []byte(`
{"id":"i1","title":"GitLab","vault":{"id":"v1","name":"Personal"},"category":"LOGIN","fields":[
  {"id":"username","type":"STRING","purpose":"USERNAME","label":"username","value":"alice","reference":"op://Personal/GitLab/username"},
  {"id":"password","type":"CONCEALED","purpose":"PASSWORD","label":"password","value":"s3cr3t!","reference":"op://Personal/GitLab/password"},
  {"id":"otp1","type":"OTP","label":"one-time password","value":"otpauth://totp/GitLab?secret=ABCDEF","totp":"123456"},
  {"id":"tok1","type":"CONCEALED","label":"token","section":{"id":"s1","label":"API"},"value":"glpat-xyz","reference":"op://Personal/GitLab/API/token"}
]}
{"id":"i2","title":"Prod DB","vault":{"id":"v2","name":"Work"},"category":"DATABASE","fields":[
  {"id":"host","type":"STRING","label":"hostname","value":"db.internal"},
  {"id":"password","type":"CONCEALED","label":"password","value":"dbpass"}
]}
{"id":"i3","title":"Visa Card","vault":{"id":"v1","name":"Personal"},"category":"CREDIT_CARD","fields":[
  {"id":"ccnum","type":"CONCEALED","label":"number","value":"4111-1111"}
]}
`)
	fullMap, err := ParseItemStream(streamJSON)
	if err != nil {
		t.Fatalf("ParseItemStream: %v", err)
	}
	if _, hasCard := fullMap["i3"]; hasCard {
		t.Fatalf("credit card must never be included in parsed stream")
	}
	if strings.Contains(string(fullMap["i1"]), "otpauth://") || strings.Contains(string(fullMap["i1"]), "123456") {
		t.Fatalf("OTP seed and live TOTP code must be stripped from snapshot item: %s", string(fullMap["i1"]))
	}

	idx := &IndexState{
		AccountScope: "",
		Categories:   PresetCategories(ScopeWork),
		Vaults:       vaults,
		VaultsRaw:    vaultsJSON,
		WhoamiRaw:    []byte(`{"url":"https://my.1password.com","email":"dev@example.com","user_uuid":"u1","account_uuid":"a1"}`),
		AccountsRaw:  []byte(`[{"url":"https://my.1password.com","email":"dev@example.com","user_uuid":"u1","account_uuid":"a1"}]`),
		Items:        summaries,
	}
	return idx, fullMap
}

func TestVaultIndexResolve(t *testing.T) {
	idx, fullMap := buildTestIndex(t)
	decrypt := func(id string) ([]byte, error) {
		b := fullMap[id]
		return append([]byte(nil), b...), nil
	}

	// 1. op vault list --format json
	res := idx.Resolve(QueryInput{Args: []string{"vault", "list", "--format", "json"}}, decrypt)
	if !res.Matched || !strings.Contains(string(res.Output), `"Personal"`) {
		t.Fatalf("vault list json failed: %+v", res)
	}

	// 2. op item list --tags dev --format json (nested tag dev/ci must match!)
	res = idx.Resolve(QueryInput{Args: []string{"item", "list", "--tags", "dev", "--format", "json"}}, decrypt)
	if !res.Matched || !strings.Contains(string(res.Output), `"GitLab"`) || strings.Contains(string(res.Output), `"Prod DB"`) {
		t.Fatalf("item list --tags dev failed: matched=%v out=%s", res.Matched, string(res.Output))
	}

	// 3. Excluded category must NOT match (must fall back to real op)
	res = idx.Resolve(QueryInput{Args: []string{"item", "list", "--categories", "Credit Card", "--format", "json"}}, decrypt)
	if res.Matched {
		t.Fatalf("excluded Credit Card category must fall through to real op")
	}

	// 4. op item get by title --format json
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "gitlab", "--format", "json"}}, decrypt)
	if !res.Matched || !strings.Contains(string(res.Output), `"s3cr3t!"`) {
		t.Fatalf("item get json failed: matched=%v out=%s", res.Matched, string(res.Output))
	}

	// 5. op item get --fields label=password --reveal
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "GitLab", "--fields", "label=password", "--reveal"}}, decrypt)
	if !res.Matched || string(res.Output) != "s3cr3t!\n" {
		t.Fatalf("item get --fields --reveal failed: matched=%v out=%q", res.Matched, string(res.Output))
	}

	// 6. op item get --fields label=password WITHOUT --reveal masks concealed value
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "GitLab", "--fields", "label=password"}}, decrypt)
	if !res.Matched || strings.Contains(string(res.Output), "s3cr3t!") {
		t.Fatalf("item get --fields without --reveal should mask concealed field: %q", string(res.Output))
	}

	// 7. op item get --fields username,password --reveal -> CSV
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "GitLab", "--fields", "username,password", "--reveal"}}, decrypt)
	if !res.Matched || string(res.Output) != "alice,s3cr3t!\n" {
		t.Fatalf("item get multi-fields CSV failed: matched=%v out=%q", res.Matched, string(res.Output))
	}

	// 8. op item get --fields label=password --format json -> JSON object
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "GitLab", "--fields", "label=password", "--format", "json"}}, decrypt)
	if !res.Matched {
		t.Fatalf("item get --fields json failed")
	}
	var fld map[string]any
	if err := json.Unmarshal(res.Output, &fld); err != nil || fld["value"] != "s3cr3t!" {
		t.Fatalf("unexpected field json: %s", string(res.Output))
	}

	// 9. op read 3-segment & 4-segment + -n
	res = idx.Resolve(QueryInput{Args: []string{"read", "op://Personal/GitLab/password"}}, decrypt)
	if !res.Matched || string(res.Output) != "s3cr3t!\n" {
		t.Fatalf("op read 3-segment failed: matched=%v out=%q", res.Matched, string(res.Output))
	}
	res = idx.Resolve(QueryInput{Args: []string{"read", "-n", "op://Personal/GitLab/API/token"}}, decrypt)
	if !res.Matched || string(res.Output) != "glpat-xyz" {
		t.Fatalf("op read 4-segment -n failed: matched=%v out=%q", res.Matched, string(res.Output))
	}

	// 10. op read on OTP field must NOT match
	res = idx.Resolve(QueryInput{Args: []string{"read", "op://Personal/GitLab/one-time password"}}, decrypt)
	if res.Matched {
		t.Fatalf("OTP field read must not resolve from snapshot")
	}

	// 11. op read with query params (?attribute=otp) must NOT match
	res = idx.Resolve(QueryInput{Args: []string{"read", "op://Personal/GitLab/password?attribute=otp"}}, decrypt)
	if res.Matched {
		t.Fatalf("query-parameter op read must fall back to real op")
	}

	// 12. Missing / excluded item must NOT match
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "Visa Card", "--format", "json"}}, decrypt)
	if res.Matched {
		t.Fatalf("excluded Visa Card must fall back to real op")
	}

	// 13. AccountScope isolation
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "GitLab", "--format", "json"}, AccountScope: "--account=other"}, decrypt)
	if res.Matched {
		t.Fatalf("different AccountScope must not match snapshot")
	}

	// 14. Bare human-readable `op item get GitLab` (masked vs --reveal)
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "GitLab"}}, decrypt)
	if !res.Matched || !strings.Contains(string(res.Output), "alice") || strings.Contains(string(res.Output), "s3cr3t!") {
		t.Fatalf("bare item get without --reveal failed: matched=%v out=%s", res.Matched, string(res.Output))
	}
	res = idx.Resolve(QueryInput{Args: []string{"item", "get", "GitLab", "--reveal"}}, decrypt)
	if !res.Matched || !strings.Contains(string(res.Output), "s3cr3t!") {
		t.Fatalf("bare item get with --reveal failed: matched=%v out=%s", res.Matched, string(res.Output))
	}

	// 15. `op whoami` & `op account list` (both text and json)
	res = idx.Resolve(QueryInput{Args: []string{"whoami"}}, decrypt)
	if !res.Matched || !strings.Contains(string(res.Output), "dev@example.com") {
		t.Fatalf("whoami text failed: matched=%v out=%s", res.Matched, string(res.Output))
	}
	res = idx.Resolve(QueryInput{Args: []string{"whoami", "--format", "json"}}, decrypt)
	if !res.Matched || !strings.Contains(string(res.Output), `"account_uuid":"a1"`) {
		t.Fatalf("whoami json failed: matched=%v out=%s", res.Matched, string(res.Output))
	}
	res = idx.Resolve(QueryInput{Args: []string{"account", "list", "--format", "json"}}, decrypt)
	if !res.Matched || !strings.Contains(string(res.Output), `"dev@example.com"`) {
		t.Fatalf("account list json failed: matched=%v out=%s", res.Matched, string(res.Output))
	}
}

func TestParseSingleItemSanitizesAndWhitelistsSummary(t *testing.T) {
	raw := []byte(`{
		"id": "db1",
		"title": "Example DB",
		"version": 2,
		"updated_at": "2026-12-18T16:03:13Z",
		"vault": {"id": "v1", "name": "Personal"},
		"category": "DATABASE",
		"tags": ["work/ops"],
		"favorite": true,
		"urls": [{"primary": true, "href": "https://db.example.com"}],
		"sections": [{"id": "s1", "label": "Secret Section"}],
		"files": [{"id": "f1", "name": "key.pem"}],
		"fields": [
			{"id": "password", "type": "CONCEALED", "label": "password", "value": "super-secret-val"},
			{"id": "otp1", "type": "OTP", "label": "one-time password", "value": "otpauth://totp/DB?secret=XYZ999", "totp": "123456"}
		]
	}`)

	meta, sanitized, ok := ParseSingleItem(raw)
	if !ok {
		t.Fatalf("expected ParseSingleItem to succeed")
	}
	if meta.ID != "db1" || meta.Title != "Example DB" || meta.VaultID != "v1" || meta.VaultName != "Personal" || meta.Category != "DATABASE" || meta.Version != 2 || !meta.Favorite {
		t.Fatalf("unexpected ItemMeta: %+v", meta)
	}
	if !strings.Contains(string(sanitized), "super-secret-val") {
		t.Fatalf("sanitized full JSON should retain non-OTP secret fields")
	}
	if strings.Contains(string(sanitized), "XYZ999") || strings.Contains(string(sanitized), "123456") || strings.Contains(string(sanitized), "otpauth://") {
		t.Fatalf("sanitized full JSON must strip OTP seed and totp: %s", string(sanitized))
	}
	sumStr := string(meta.SummaryJSON)
	for _, forbidden := range []string{"super-secret-val", `"fields"`, `"files"`, `"sections"`, "XYZ999", "123456"} {
		if strings.Contains(sumStr, forbidden) {
			t.Fatalf("SummaryJSON must not contain %s: %s", forbidden, sumStr)
		}
	}
	for _, want := range []string{`"id":"db1"`, `"title":"Example DB"`, `"tags":["work/ops"]`, `"urls"`} {
		if !strings.Contains(sumStr, want) {
			t.Fatalf("SummaryJSON missing expected metadata %s: %s", want, sumStr)
		}
	}

	// Excluded sensitive categories must be rejected.
	for _, cat := range []string{"CREDIT_CARD", "BANK_ACCOUNT", "PASSPORT", "DRIVER_LICENSE", "SOCIAL_SECURITY_NUMBER", "IDENTITY"} {
		excluded := []byte(`{"id":"x1","title":"Sensitive","vault":{"id":"v1","name":"Personal"},"category":"` + cat + `"}`)
		if _, _, ok := ParseSingleItem(excluded); ok {
			t.Fatalf("category %s must be rejected by ParseSingleItem", cat)
		}
	}

	// Non-JSON, trailing objects, or incomplete objects must be rejected.
	invalidInputs := [][]byte{
		[]byte("ID: db1\nTitle: Example DB\n"),
		[]byte(`{"id":"a","title":"A","vault":{"id":"v1"},"category":"LOGIN"}{"id":"b"}`),
		[]byte(`[{"id":"a","title":"A","vault":{"id":"v1"},"category":"LOGIN"}]`),
		[]byte(`{"id":"a","title":"","vault":{"id":"v1"},"category":"LOGIN"}`),
		[]byte(`{"id":"a","title":"A","vault":{},"category":"LOGIN"}`),
	}
	for _, in := range invalidInputs {
		if _, _, ok := ParseSingleItem(in); ok {
			t.Fatalf("expected invalid input to be rejected: %q", string(in))
		}
	}
}

func TestCanonicalItemHash(t *testing.T) {
	a := []byte(`{"id":"i1","title":"SSH Key","version":1,"fields":[{"id":"public_key","value":"ssh-ed25519 AAA"}]}`)
	b := []byte("{\n  \"fields\": [\n    {\"value\": \"ssh-ed25519 AAA\", \"id\": \"public_key\"}\n  ],\n  \"version\": 1,\n  \"title\": \"SSH Key\",\n  \"id\": \"i1\"\n}")
	c := []byte(`{"id":"i1","title":"SSH Key","version":2,"fields":[{"id":"public_key","value":"ssh-ed25519 BBB"}]}`)

	ha, ok := CanonicalItemHash(a)
	if !ok || len(ha) != 64 {
		t.Fatalf("CanonicalItemHash(a) failed: ok=%v hash=%q", ok, ha)
	}
	hb, ok := CanonicalItemHash(b)
	if !ok || ha != hb {
		t.Fatalf("expected identical hash across whitespace/key order: %q vs %q", ha, hb)
	}
	hc, ok := CanonicalItemHash(c)
	if !ok || ha == hc {
		t.Fatalf("expected distinct hash for changed item: %q vs %q", ha, hc)
	}
	if _, ok := CanonicalItemHash([]byte("not json")); ok {
		t.Fatalf("expected invalid JSON to fail CanonicalItemHash")
	}
	if _, ok := CanonicalItemHash([]byte("[]")); ok {
		t.Fatalf("expected non-object JSON to fail CanonicalItemHash")
	}
}

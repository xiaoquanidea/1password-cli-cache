package vaultindex

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func buildTestShieldIndex(t *testing.T) (*IndexState, DecryptItemFunc) {
	t.Helper()
	fullItem := []byte(`{
		"id": "item-hgj-1",
		"title": "HGJ LDAP · blue.bot",
		"vault": {"id": "v-personal", "name": "Personal"},
		"category": "LOGIN",
		"fields": [
			{"id": "username", "label": "username", "type": "STRING", "value": "blue.bot"},
			{"id": "password", "label": "password", "type": "CONCEALED", "value": "SUPER-SECRET-NEVER-LEAK"}
		]
	}`)
	otherItem := []byte(`{
		"id": "item-db-1",
		"title": "Prod Postgres",
		"vault": {"id": "v-personal", "name": "Personal"},
		"category": "DATABASE",
		"fields": [
			{"id": "password", "label": "password", "type": "CONCEALED", "value": "DB-SECRET-NEVER-LEAK"}
		]
	}`)
	items := []ItemMeta{
		{
			ID:          "item-hgj-1",
			Title:       "HGJ LDAP · blue.bot",
			VaultID:     "v-personal",
			VaultName:   "Personal",
			Category:    "LOGIN",
			SummaryJSON: json.RawMessage(`{"id":"item-hgj-1","title":"HGJ LDAP · blue.bot","vault":{"id":"v-personal","name":"Personal"},"category":"LOGIN"}`),
		},
		{
			ID:          "item-db-1",
			Title:       "Prod Postgres",
			VaultID:     "v-personal",
			VaultName:   "Personal",
			Category:    "DATABASE",
			SummaryJSON: json.RawMessage(`{"id":"item-db-1","title":"Prod Postgres","vault":{"id":"v-personal","name":"Personal"},"category":"DATABASE"}`),
		},
	}
	idx := &IndexState{
		Categories: []string{"Login", "Database", "Server", "SSH Key", "API Credential"},
		Vaults:     []Vault{{ID: "v-personal", Name: "Personal"}},
		VaultsRaw:  json.RawMessage(`[{"id":"v-personal","name":"Personal"}]`),
		Items:      items,
		ListItems:  items,
	}
	plainByID := map[string][]byte{
		"item-hgj-1": fullItem,
		"item-db-1":  otherItem,
	}
	decrypt := func(id string) ([]byte, error) {
		b, ok := plainByID[id]
		if !ok {
			return nil, errors.New("not found")
		}
		cp := make([]byte, len(b))
		copy(cp, b)
		return cp, nil
	}
	return idx, decrypt
}

func TestMissShieldUnknownVaultAcrossCommands(t *testing.T) {
	idx, decrypt := buildTestShieldIndex(t)

	cases := []struct {
		name string
		args []string
	}{
		{"item list unknown vault", []string{"item", "list", "--vault", "BlueIce-Dev"}},
		{"item get unknown vault", []string{"item", "get", "HGJ LDAP · blue.bot", "--vault", "BlueIce-Dev"}},
		{"read unknown vault", []string{"read", "op://BlueIce-Dev/HGJ LDAP · blue.bot/password"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := idx.Resolve(QueryInput{Args: tc.args}, decrypt)
			if res.Matched {
				t.Fatalf("expected miss, got matched")
			}
			if res.MissReason != "unknown_vault" {
				t.Fatalf("MissReason = %q, want unknown_vault", res.MissReason)
			}
			if !res.AuthoritativeMiss {
				t.Fatalf("expected AuthoritativeMiss=true for %v", tc.args)
			}
			if !strings.Contains(res.DenyMessage, "Personal") || !strings.Contains(res.DenyMessage, "OP_NO_CACHE=1") {
				t.Fatalf("DenyMessage missing vault hint or escape hatch: %q", res.DenyMessage)
			}
			if strings.Contains(res.DenyMessage, "SUPER-SECRET-NEVER-LEAK") {
				t.Fatalf("DenyMessage leaked secret!")
			}
		})
	}
}

func TestMissShieldItemNotFoundSuggestsSimilarTitleWithoutSecrets(t *testing.T) {
	idx, decrypt := buildTestShieldIndex(t)

	// Reproduces real incident: missing middle dot "·" in item title
	resRead := idx.Resolve(QueryInput{Args: []string{"read", "op://Personal/HGJ LDAP blue.bot/password"}}, decrypt)
	if resRead.Matched || resRead.MissReason != "item_not_found" || !resRead.AuthoritativeMiss {
		t.Fatalf("unexpected read result: %+v", resRead)
	}
	if !strings.Contains(resRead.DenyMessage, `"HGJ LDAP · blue.bot"`) {
		t.Fatalf("expected fuzzy title suggestion in DenyMessage, got: %q", resRead.DenyMessage)
	}
	if strings.Contains(resRead.DenyMessage, "SUPER-SECRET-NEVER-LEAK") {
		t.Fatalf("DenyMessage must never leak secret values!")
	}

	resGet := idx.Resolve(QueryInput{Args: []string{"item", "get", "HGJ LDAP blue.bot"}}, decrypt)
	if resGet.Matched || resGet.MissReason != "item_not_found" || !resGet.AuthoritativeMiss {
		t.Fatalf("unexpected item get result: %+v", resGet)
	}
	if !strings.Contains(resGet.DenyMessage, `"HGJ LDAP · blue.bot"`) {
		t.Fatalf("expected fuzzy suggestion for item get, got: %q", resGet.DenyMessage)
	}
}

func TestMissShieldFieldNotFoundAndOTPBypass(t *testing.T) {
	idx, decrypt := buildTestShieldIndex(t)

	// Missing normal field on cached item -> authoritative field_not_found
	resRead := idx.Resolve(QueryInput{Args: []string{"read", "op://Personal/HGJ LDAP · blue.bot/api_token"}}, decrypt)
	if resRead.Matched || resRead.MissReason != "field_not_found" || !resRead.AuthoritativeMiss {
		t.Fatalf("expected authoritative field_not_found for op read, got %+v", resRead)
	}
	if !strings.Contains(resRead.DenyMessage, "item-hgj-1") || strings.Contains(resRead.DenyMessage, "SUPER-SECRET-NEVER-LEAK") {
		t.Fatalf("unexpected field_not_found DenyMessage: %q", resRead.DenyMessage)
	}

	resGet := idx.Resolve(QueryInput{Args: []string{"item", "get", "HGJ LDAP · blue.bot", "--fields", "label=nonexistent"}}, decrypt)
	if resGet.Matched || resGet.MissReason != "field_not_found" || !resGet.AuthoritativeMiss {
		t.Fatalf("expected authoritative field_not_found for op item get --fields, got %+v", resGet)
	}

	// Unsupported --fields selector syntax MUST NOT be treated as authoritative field_not_found,
	// even when combined with a missing earlier spec.
	resUnsup := idx.Resolve(QueryInput{Args: []string{"item", "get", "HGJ LDAP · blue.bot", "--fields", "purpose=PASSWORD"}}, decrypt)
	if resUnsup.Matched || resUnsup.AuthoritativeMiss {
		t.Fatalf("unsupported --fields selector must fall back safely, got %+v", resUnsup)
	}
	resMixedUnsup := idx.Resolve(QueryInput{Args: []string{"item", "get", "HGJ LDAP · blue.bot", "--fields", "label=nonexistent,purpose=PASSWORD"}}, decrypt)
	if resMixedUnsup.Matched || resMixedUnsup.AuthoritativeMiss {
		t.Fatalf("mixed missing + unsupported --fields selector must fall back safely, got %+v", resMixedUnsup)
	}

	// OTP field MUST NOT be blocked authoritatively (must fall back to real op)
	resOTPRead := idx.Resolve(QueryInput{Args: []string{"read", "op://Personal/HGJ LDAP · blue.bot/otp"}}, decrypt)
	if resOTPRead.Matched || resOTPRead.AuthoritativeMiss {
		t.Fatalf("OTP read must not be authoritatively blocked, got %+v", resOTPRead)
	}
	resOTPGet := idx.Resolve(QueryInput{Args: []string{"item", "get", "HGJ LDAP · blue.bot", "--fields", "label=one-time password"}}, decrypt)
	if resOTPGet.Matched || resOTPGet.AuthoritativeMiss {
		t.Fatalf("OTP item get must not be authoritatively blocked, got %+v", resOTPGet)
	}
	resOTPSection := idx.Resolve(QueryInput{Args: []string{"item", "get", "HGJ LDAP · blue.bot", "--fields", "Security.otp"}}, decrypt)
	if resOTPSection.Matched || resOTPSection.AuthoritativeMiss {
		t.Fatalf("section.otp item get must not be authoritatively blocked, got %+v", resOTPSection)
	}
}

func TestMissShieldRespectsSafetyBoundaries(t *testing.T) {
	// 1. Excluded category must never be authoritatively blocked
	idx, decrypt := buildTestShieldIndex(t)
	resCat := idx.Resolve(QueryInput{Args: []string{"item", "list", "--categories", "Credit Card"}}, decrypt)
	if resCat.Matched || resCat.MissReason != "excluded_or_uncovered_category" || resCat.AuthoritativeMiss {
		t.Fatalf("excluded category must fall back safely, got %+v", resCat)
	}

	// 2. Incomplete snapshot or intersecting MissingScopes disables authoritative miss
	idxMissing, decrypt2 := buildTestShieldIndex(t)
	idxMissing.MissingScopes = []IncompleteScope{{VaultID: "v-personal", VaultName: "Personal", Category: "LOGIN"}}
	resMiss := idxMissing.Resolve(QueryInput{Args: []string{"read", "op://Personal/Newly Added/password"}}, decrypt2)
	if resMiss.Matched || resMiss.MissReason != "item_not_found" || resMiss.AuthoritativeMiss {
		t.Fatalf("intersecting MissingScopes must disable AuthoritativeMiss, got %+v", resMiss)
	}

	// 3. TagsFilter narrowed snapshot must not assert item does not exist
	idxTags, decrypt3 := buildTestShieldIndex(t)
	idxTags.TagsFilter = []string{"dev"}
	resTag := idxTags.Resolve(QueryInput{Args: []string{"item", "get", "Missing Item"}}, decrypt3)
	if resTag.Matched || resTag.AuthoritativeMiss {
		t.Fatalf("TagsFilter snapshot must disable AuthoritativeMiss, got %+v", resTag)
	}

	// 4. Ambiguous vault name (>1 matching vaults) must return ambiguous_vault and fall back
	idxAmb, decrypt4 := buildTestShieldIndex(t)
	idxAmb.Vaults = []Vault{{ID: "v1", Name: "Shared"}, {ID: "v2", Name: "Shared"}}
	resAmb := idxAmb.Resolve(QueryInput{Args: []string{"item", "list", "--vault", "Shared"}}, decrypt4)
	if resAmb.Matched || resAmb.MissReason != "ambiguous_vault" || resAmb.AuthoritativeMiss {
		t.Fatalf("ambiguous vault must not be authoritatively blocked, got %+v", resAmb)
	}
}

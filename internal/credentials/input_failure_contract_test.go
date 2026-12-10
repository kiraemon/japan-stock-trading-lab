package credentials

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInvalidCredentialConfigStopsBeforeDecryptionOrCLI(t *testing.T) {
	for _, tc := range []struct {
		name, environment, want string
		config                  []byte
	}{
		{"unknown environment", "unknown", "接続環境", nil},
		{"missing", "test", "ローカル設定がありません", nil},
		{"non-file configuration", "test", "設定を読み取れません", nil},
		{"oversized", "test", "設定を読み取れません", bytes.Repeat([]byte{' '}, 65537)},
		{"malformed JSON", "test", "設定の形式が不正", []byte(`{"synthetic-config-marker":`)},
		{"unsupported version", "test", "設定の形式が不正", []byte(`{"version":2,"protected_token":"YQ=="}`)},
		{"missing ciphertext", "test", "設定の形式が不正", []byte(`{"version":1}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "secrets", "onepassword.json")
			if tc.name == "non-file configuration" {
				if err := os.MkdirAll(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.config != nil {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, tc.config, 0600); err != nil {
					t.Fatal(err)
				}
			}
			value, err := resolve(t.Context(), root, tc.environment, func([]byte) ([]byte, error) {
				t.Fatal("invalid configuration reached decryption")
				return nil, nil
			}, func(context.Context, string, string, []byte) (string, error) {
				t.Fatal("invalid configuration reached CLI reader")
				return "", nil
			})
			if value != "" || err == nil || !strings.Contains(err.Error(), tc.want) ||
				strings.Contains(err.Error(), "synthetic-config-marker") {
				t.Fatalf("invalid configuration returned %q, %v", value, err)
			}
		})
	}
}

func TestRejectedSyntheticTokenIsClearedBeforeReturning(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "secrets", "onepassword.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(config{
		Version: 1, References: map[string]string{"test": "op://fixture-vault/item/password"},
		ProtectedToken: []byte("synthetic-placeholder"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, token := range [][]byte{[]byte("too-short"), bytes.Repeat([]byte{'x'}, 16385), []byte("synthetic-invalid\nline")} {
		value, err := resolve(t.Context(), root, "test", func([]byte) ([]byte, error) {
			return token, nil
		}, func(context.Context, string, string, []byte) (string, error) {
			t.Fatal("rejected token reached CLI reader")
			return "", nil
		})
		if value != "" || err == nil || !strings.Contains(err.Error(), "トークンの形式が不正") ||
			!bytes.Equal(token, make([]byte, len(token))) {
			t.Fatalf("rejected token was exposed, used or left uncleared: %v", err)
		}
	}
}

func TestMissingJQuantsConfigurationAndEmptyCLITokenFailClosed(t *testing.T) {
	root := t.TempDir()
	if value, err := OnePassword(t.Context(), root, "test"); value != "" || err == nil || !strings.Contains(err.Error(), "ローカル設定がありません") {
		t.Fatalf("missing broker configuration returned %q, %v", value, err)
	}
	if value, err := JQuants(t.Context(), root); value != "" || err == nil || !strings.Contains(err.Error(), "ローカル設定がありません") {
		t.Fatalf("missing configuration returned %q, %v", value, err)
	}
	if value, err := readSecret(t.Context(), filepath.Join(root, "must-not-run.exe"), "op://fixture-vault/item/password", nil); value != "" ||
		err == nil || !strings.Contains(err.Error(), "トークンがありません") {
		t.Fatalf("empty token did not fail before CLI execution: %q, %v", value, err)
	}
}

package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestContentAddressedStorageFailureDoesNotClaimAStableArtifact(t *testing.T) {
	for _, tc := range []struct {
		stage, reason string
		calls         []string
	}{
		{"stat", "研究出力先を確認できません", []string{"stat"}},
		{"remove", "重複した研究出力を整理できません", []string{"stat", "remove"}},
		{"rename", "研究データを確定できません", []string{"stat", "rename"}},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			t.Chdir(t.TempDir())
			const prefix = "synthetic-content"
			path, raw, err := save(prefix, map[string]bool{"synthetic": true})
			if err != nil {
				t.Fatal(err)
			}
			stable := filepath.Join(filepath.Dir(path), prefix+"-"+hash(raw)+".json")
			if tc.stage != "rename" {
				if err := os.WriteFile(stable, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			fault := errors.New("synthetic content storage failure")
			var calls []string
			got, output, err := finalizeContentAddressed(prefix, path, raw, contentAddressedFiles{
				lstat: func(name string) (os.FileInfo, error) {
					calls = append(calls, "stat")
					if name != stable {
						t.Fatalf("checked an unexpected destination: %s", name)
					}
					if tc.stage == "stat" {
						return nil, fault
					}
					return os.Lstat(name)
				},
				remove: func(name string) error {
					calls = append(calls, "remove")
					if name != path {
						t.Fatalf("attempted to remove existing evidence: %s", name)
					}
					return fault
				},
				rename: func(from, to string) error {
					calls = append(calls, "rename")
					if from != path || to != stable {
						t.Fatalf("unexpected publication paths: %s → %s", from, to)
					}
					return fault
				},
			})
			if got != "" || output != nil || err == nil || err.Error() != tc.reason || !slices.Equal(calls, tc.calls) {
				t.Fatalf("failed finalization was exposed as published: %q, %v, %v", got, output, err)
			}
			if data, err := os.ReadFile(path); err != nil || !slices.Equal(data, raw) {
				t.Fatalf("failed finalization lost the generated artifact: %q, %v", data, err)
			}
			if existing, err := os.ReadFile(stable); tc.stage == "rename" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("failed rename produced a new stable artifact: %q, %v", existing, err)
				}
			} else if err != nil || !slices.Equal(existing, raw) {
				t.Fatalf("failed finalization changed an existing stable artifact: %q, %v", existing, err)
			}
		})
	}
}

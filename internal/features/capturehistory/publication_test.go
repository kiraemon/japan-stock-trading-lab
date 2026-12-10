package capturehistory

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

type publicationFaultFile struct {
	*os.File
	fail   string
	stages *[]string
}

func (f publicationFaultFile) Sync() error {
	*f.stages = append(*f.stages, "sync")
	if f.fail == "sync" {
		return errors.New("synthetic sync failure")
	}
	return f.File.Sync()
}

func (f publicationFaultFile) Close() error {
	*f.stages = append(*f.stages, "close")
	err := f.File.Close()
	if err == nil && f.fail == "close" {
		return errors.New("synthetic close failure")
	}
	return err
}

func TestCapturePublicationStopsAtFilesystemFailureAndCleansTemporaryFile(t *testing.T) {
	for _, format := range []struct {
		name, createMessage, syncMessage, closeMessage, renameMessage string
		spec                                                          capturePublication
		payload                                                       any
	}{
		{"history", "履歴ファイルを作成できません", "履歴JSONを同期できません", "履歴JSONを閉じられません", "履歴JSONを確定できません", historyPublication, Archive{Version: 1}},
		{"aligned", "毎分履歴の記録を作成できません", "毎分履歴の記録を同期できません", "毎分履歴の記録を閉じられません", "毎分履歴の記録を確定できません", alignedPublication, AlignedRound{Date: "2026-10-15"}},
	} {
		for _, tc := range []struct {
			stage, want string
			order       []string
		}{
			{"create", format.createMessage, []string{"create"}},
			{"sync", format.syncMessage, []string{"create", "sync", "close"}},
			{"close", format.closeMessage, []string{"create", "sync", "close"}},
			{"rename", format.renameMessage + "（OSコード=5）", []string{"create", "sync", "close", "rename"}},
		} {
			t.Run(format.name+"/"+tc.stage, func(t *testing.T) {
				dir := t.TempDir()
				previous := filepath.Join(dir, format.name+"-previous.json")
				if err := os.WriteFile(previous, []byte("preserve"), 0600); err != nil {
					t.Fatal(err)
				}
				var stages []string
				files := captureFiles{
					createTemp: func(directory, pattern string) (temporaryCaptureFile, error) {
						stages = append(stages, "create")
						if tc.stage == "create" {
							return nil, errors.New("synthetic creation failure")
						}
						f, err := os.CreateTemp(directory, pattern)
						if err != nil {
							return nil, err
						}
						return publicationFaultFile{File: f, fail: tc.stage, stages: &stages}, nil
					},
					rename: func(source, destination string) error {
						stages = append(stages, "rename")
						if filepath.Dir(source) != dir || filepath.Dir(destination) != dir ||
							!strings.HasPrefix(filepath.Base(destination), format.name+"-") || filepath.Ext(destination) != ".json" {
							t.Fatalf("unexpected publication destination: %q to %q", source, destination)
						}
						return &os.LinkError{Op: "rename", Old: source, New: destination, Err: syscall.Errno(5)}
					},
				}
				path, err := files.publish(dir, format.payload, format.spec)
				if path != "" || err == nil || err.Error() != tc.want || !slices.Equal(stages, tc.order) {
					t.Fatalf("publication reported %q, %v after %v, want %v", path, err, stages, tc.order)
				}
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(previous) {
					t.Fatalf("unexpected artifacts after failed publication: %v, %v", entries, err)
				}
				if raw, err := os.ReadFile(previous); err != nil || string(raw) != "preserve" {
					t.Fatalf("previous artifact changed: %q, %v", raw, err)
				}
			})
		}
	}
}

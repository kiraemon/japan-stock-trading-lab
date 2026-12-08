package paperrecordingv3

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveStorageFailureLeavesOriginalRecoverableAndDoesNotCertifyGzip(t *testing.T) {
	for _, stage := range []string{"source changed", "source unavailable", "sync", "close", "gzip hash unavailable"} {
		t.Run(stage, func(t *testing.T) {
			dir, w := newSmall(t, smallOptions())
			appendN(t, w, 1)
			finish(t, w)
			segment := filepath.Join(dir, segmentName(1))
			before, err := os.ReadFile(segment)
			if err != nil {
				t.Fatal(err)
			}
			files := systemArchiveFiles()
			failure := errors.New("synthetic archive file unavailable")
			created := 0
			switch stage {
			case "source changed":
				files.hash = func(path string) (string, int64, error) {
					if path != segment {
						t.Fatalf("compressed output was used after the source hash changed: %s", path)
					}
					return Hash([]byte("different sealed bytes")), int64(len(before)), nil
				}
			case "source unavailable":
				files.open = func(path string) (io.ReadCloser, error) {
					if path != segment {
						t.Fatalf("unexpected source: %s", path)
					}
					return nil, failure
				}
			case "gzip hash unavailable":
				files.hash = func(path string) (string, int64, error) {
					if path == segment+".gz" {
						return "", 0, failure
					}
					return HashFile(path)
				}
			}
			create := files.create
			files.create = func(path string) (File, error) {
				created++
				if path != segment+".gz" {
					t.Fatalf("unexpected archive destination: %s", path)
				}
				file, err := create(path)
				if err != nil {
					return nil, err
				}
				if stage == "sync" || stage == "close" {
					armed := true
					return faultFile{File: file, mode: stage, armed: &armed}, nil
				}
				return file, nil
			}
			err = archiveClosed(dir, 1, files)
			wantCreates := 1
			switch stage {
			case "source changed":
				wantCreates = 0
				if err == nil || err.Error() != "raw seal mismatch" {
					t.Fatalf("changed seal was accepted: %v", err)
				}
			case "source unavailable":
				wantCreates = 0
				fallthrough
			case "gzip hash unavailable":
				if !errors.Is(err, failure) {
					t.Fatalf("archive lost the I/O failure: %v", err)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), "gzip save failed") {
					t.Fatalf("archive ignored the failed %s: %v", stage, err)
				}
			}
			if created != wantCreates {
				t.Fatalf("unexpected number of output files created: %d", created)
			}
			if _, err := os.Stat(segment + ".gzip.json"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed archive published a receipt: %v", err)
			}
			if after, err := os.ReadFile(segment); err != nil || !bytes.Equal(after, before) {
				t.Fatalf("failed archive changed the original: %v", err)
			}
			if r := Recover(dir, RecoverOptions{PreferCompressed: true}); r.Issue == "" || r.RunComplete || r.VerifiedSequence != 0 {
				t.Fatalf("compressed recovery trusted an uncertified archive: %+v", r)
			}
			if r := Recover(dir, RecoverOptions{}); r.Issue != "" || !r.RunComplete || r.VerifiedSequence != 1 {
				t.Fatalf("original no longer replays: %+v", r)
			}
		})
	}
}

func TestArchiveRejectsMissingSessionHeaderWithoutCreatingFiles(t *testing.T) {
	dir := t.TempDir()
	if err := ArchiveClosed(dir, 1); err == nil || !strings.Contains(err.Error(), "header_invalid") {
		t.Fatalf("archive of an uninitialized session returned %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("archive created evidence for an uninitialized session: %v, %v", files, err)
	}
}

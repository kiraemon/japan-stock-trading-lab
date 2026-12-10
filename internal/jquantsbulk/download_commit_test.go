package jquantsbulk

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type faultyBulkFile struct {
	*os.File
	stage string
}

func (f faultyBulkFile) Sync() error {
	if f.stage == "sync" {
		return errors.New("synthetic sync failure")
	}
	return f.File.Sync()
}

func (f faultyBulkFile) Close() error {
	err := f.File.Close()
	if err == nil && f.stage == "close" {
		return errors.New("synthetic close failure")
	}
	return err
}

func TestBulkDownloadDoesNotCertifyFailedArchivePublication(t *testing.T) {
	for _, tc := range []struct{ stage, reason string }{
		{"create", "bulkファイルを保存できません"},
		{"overlength", "bulk保存が未完了"},
		{"sync", "bulk保存が未完了"},
		{"close", "bulk保存が未完了"},
		{"rename", "bulk保存を確定できません"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			dir := t.TempDir()
			const priorName, priorContent = "previous.csv.gz", "verified synthetic original"
			if err := os.WriteFile(filepath.Join(dir, priorName), []byte(priorContent), 0600); err != nil {
				t.Fatal(err)
			}
			body := "abc"
			if tc.stage == "overlength" {
				body += "!"
			}
			entry := File{Key: "synthetic.csv.gz", Size: 3}
			err := saveBulkDownload(dir, &entry, strings.NewReader(body), func(dir, pattern string) (bulkTempFile, error) {
				if tc.stage == "create" {
					return nil, errors.New("synthetic create failure")
				}
				file, err := os.CreateTemp(dir, pattern)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = file.Close() })
				if tc.stage == "rename" {
					base := strings.TrimPrefix(strings.TrimSuffix(filepath.Base(file.Name()), ".tmp"), ".")
					if err := os.Mkdir(filepath.Join(dir, base+".csv.gz"), 0700); err != nil {
						t.Fatal(err)
					}
				}
				return faultyBulkFile{file, tc.stage}, nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.reason) || entry.Local != "" || entry.SHA256 != "" {
				t.Fatalf("failed download was certified: %+v, %v", entry, err)
			}
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range files {
				if item.Name() != priorName && !(tc.stage == "rename" && item.IsDir()) {
					t.Fatalf("failed download left %q", item.Name())
				}
			}
			if after, err := os.ReadFile(filepath.Join(dir, priorName)); err != nil || string(after) != priorContent {
				t.Fatalf("original evidence changed: %q, %v", after, err)
			}
		})
	}
}

func TestBulkListsInStableOrderAndStopsBeforeTryingTheNextFile(t *testing.T) {
	c, _ := fixtureClient(t, http.StatusOK)
	const first = "equities/bars/minute/fixture_202606_01.csv.gz"
	const second = "equities/bars/minute/fixture_202606_02.csv.gz"
	var requested []string
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		requested = append(requested, req.URL.Path)
		body := ""
		switch req.URL.Path {
		case "/v2/bulk/list":
			body = `{"data":[{"Key":"` + second + `","Size":3,"LastModified":"2026-07-01T00:00:00Z"},{"Key":"` + first + `","Size":3,"LastModified":"2026-07-01T00:00:00Z"}]}`
		case "/v2/bulk/get":
			if req.URL.Query().Get("key") != first {
				t.Errorf("download started outside stable listing order: %s", req.URL.Path)
			}
			body = `{"url":"https://example.invalid/not-a-storage-host?signature=synthetic-link"}`
		default:
			t.Errorf("unapproved storage target reached the transport: %s", req.URL.Host)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	dir := t.TempDir()
	err := c.capture(t.Context(), dir, false)
	if err == nil || !strings.Contains(err.Error(), "hostname=example.invalid") || strings.Contains(err.Error(), "synthetic-link") ||
		strings.Join(requested, ",") != "/v2/bulk/list,/v2/bulk/get" || len(c.report.Files) != 2 ||
		c.report.Files[0].Key != first || c.report.Files[1].Key != second {
		t.Fatalf("bad download target or incorrect listing order: files=%+v requests=%v err=%v", c.report.Files, requested, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("rejected download wrote a file: %v, %v", files, err)
	}
}

func TestBulkCompatibilityEntryRejectsBadMonthBeforeProviderUse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "synthetic-output")
	r, err := Capture(t.Context(), "synthetic-key", "2026-13", dir, true, false)
	if err == nil || !strings.Contains(err.Error(), "YYYY-MM") || r.Complete || r.Requests != 0 || r.Dataset != "" {
		t.Fatalf("minute compatibility entry started an invalid capture: %+v, %v", r, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid capture wrote output: %v", err)
	}
}

func TestBulkStopsWhenProviderRejectsFileMetadata(t *testing.T) {
	c, _ := fixtureClient(t, http.StatusOK)
	original := c.http.Transport
	calls := 0
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path == "/v2/bulk/get" {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader("synthetic provider body"))}, nil
		}
		return original.RoundTrip(req)
	})
	dir := t.TempDir()
	err := c.capture(t.Context(), dir, false)
	if err == nil || !strings.Contains(err.Error(), "status=429") || strings.Contains(err.Error(), "synthetic provider body") ||
		calls != 2 || c.report.LastStatus != 429 || len(c.report.Files) != 1 || c.report.Files[0].Local != "" || c.report.Files[0].SHA256 != "" {
		t.Fatalf("file metadata rejection changed the capture contract: calls=%d report=%+v err=%v", calls, c.report, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("metadata rejection wrote a file: %v, %v", files, err)
	}
}

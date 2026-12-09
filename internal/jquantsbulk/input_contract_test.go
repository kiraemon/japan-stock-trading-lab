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

func TestBulkCapturePreflightRejectsInvalidOptionsWithoutStartingARequest(t *testing.T) {
	for _, tc := range []struct {
		name, month, key string
		dataset          Dataset
		list, calendar   bool
	}{
		{"invalid_month", "2026-13", "synthetic-key", Minute, true, false},
		{"empty_key", "2026-06", "", Minute, true, false},
		{"control_character_in_key", "2026-06", "synthetic\nkey", Minute, true, false},
		{"calendar_with_nonminute_dataset", "2026-06", "synthetic-key", Daily, false, true},
		{"list_and_calendar", "2026-06", "synthetic-key", Minute, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "capture")
			report, err := CaptureDataset(t.Context(), tc.key, tc.month, directory, tc.dataset, tc.list, tc.calendar)
			if err == nil || report.Complete || report.Requests != 0 || !report.Captured.IsZero() || len(report.Files) != 0 {
				t.Fatalf("invalid capture reached the provider: %+v, %v", report, err)
			}
			if _, err := os.Stat(directory); !os.IsNotExist(err) {
				t.Fatalf("invalid capture created the output directory: %v", err)
			}
		})
	}
}

func TestBulkCaptureRejectsAnUnusableListingBeforeDownloads(t *testing.T) {
	const first = `{"Key":"equities/bars/minute/fixture_202606_01.csv.gz","Size":536870912,"LastModified":"2026-07-01T00:00:00Z"}`
	const second = `{"Key":"equities/bars/minute/fixture_202606_02.csv.gz","Size":536870912,"LastModified":"2026-07-01T00:00:00Z"}`
	const last = `{"Key":"equities/bars/minute/fixture_202606_03.csv.gz","Size":1,"LastModified":"2026-07-01T00:00:00Z"}`
	for _, tc := range []struct{ name, body, reason string }{
		{"metadata_transport_failure", "", "bulk API通信に失敗"},
		{"unreadable_metadata", strings.Repeat(" ", (1<<20)+1), "メタデータの読込上限"},
		{"empty_listing", `{"data":[]}`, "bulk一覧の形式/件数"},
		{"duplicate_file", `{"data":[` + first + `,` + first + `]}`, "bulk一覧を確認"},
		{"invalid_file_size", `{"data":[` + strings.Replace(last, `"Size":1`, `"Size":1.5`, 1) + `]}`, "bulk一覧を確認"},
		{"total_over_cap", `{"data":[` + first + `,` + second + `,` + last + `]}`, "総取得上限1GiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := fixtureClient(t, http.StatusOK)
			requests := 0
			c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.Host != "api.jquants.com" || req.URL.Path != "/v2/bulk/list" {
					t.Errorf("invalid listing reached another endpoint: %s", req.URL.Path)
				}
				if tc.body == "" {
					return nil, errors.New("synthetic transport detail")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			dir := filepath.Join(t.TempDir(), "capture")
			err := c.capture(t.Context(), dir, false)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || strings.Contains(err.Error(), "synthetic transport detail") ||
				requests != 1 || len(c.report.Files) != 0 {
				t.Fatalf("bad listing returned %v, requests=%d, files=%d", err, requests, len(c.report.Files))
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("unusable listing created an output directory: %v", err)
			}
		})
	}
}

func TestBulkDownloadDoesNotPublishAfterProviderOrLocalStorageFailures(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		calls      int
	}{
		{"obstructed_directory", "bulk保存先を作成できません", 1},
		{"invalid_link_json", "bulk URL応答の形式", 2},
		{"missing_link", "許可したHTTPSホスト", 2},
		{"unexpected_storage_status", "応答/サイズ", 3},
		{"storage_transfer_failed", "bulkファイル取得に失敗", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := fixtureClient(t, http.StatusOK)
			original := c.http.Transport
			requests := 0
			c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.Path == "/v2/bulk/get" {
					switch tc.name {
					case "invalid_link_json":
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"url":`))}, nil
					case "missing_link":
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
					}
				}
				if req.URL.Host == storageHost && tc.name == "storage_transfer_failed" {
					return nil, errors.New("synthetic storage error")
				}
				resp, err := original.RoundTrip(req)
				if req.URL.Host == storageHost && tc.name == "unexpected_storage_status" {
					resp.StatusCode = http.StatusBadGateway
				}
				return resp, err
			})
			directory := filepath.Join(t.TempDir(), "capture")
			if tc.name == "obstructed_directory" {
				if err := os.WriteFile(directory, []byte("fixture obstruction"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			err := c.capture(t.Context(), directory, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "synthetic-secret") || requests != tc.calls ||
				len(c.report.Files) != 1 || c.report.Files[0].Local != "" || c.report.Files[0].SHA256 != "" {
				t.Fatalf("failed storage published a file: %v, requests=%d, report=%+v", err, requests, c.report)
			}
			if tc.name != "obstructed_directory" {
				entries, err := os.ReadDir(directory)
				if err != nil || len(entries) != 0 {
					t.Fatalf("failed download left a file: %v, %v", entries, err)
				}
			}
		})
	}
}

func TestBulkCaptureRejectsMissingContextBeforeFirstRequest(t *testing.T) {
	report, err := CaptureDataset(nil, "synthetic-key", "2026-06", t.TempDir(), Minute, true, false)
	if err == nil || err.Error() != "bulk要求を作成できません" || report.Requests != 0 || report.Complete || len(report.Files) != 0 {
		t.Fatalf("missing context began a capture: %+v, error=%v", report, err)
	}
}

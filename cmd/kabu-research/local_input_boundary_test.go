package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type localInputProbe struct {
	source  io.Reader
	bytes   int
	closes  int
	failure error
}

func (p *localInputProbe) Read(buf []byte) (int, error) {
	n, err := p.source.Read(buf)
	p.bytes += n
	if p.failure != nil {
		return n, p.failure
	}
	return n, err
}

func (p *localInputProbe) Close() error {
	p.closes++
	return nil
}

func TestLocalInputReaderChecksLimitBeforeAndAfterOpening(t *testing.T) {
	const limit = 3
	path := filepath.Join(t.TempDir(), "synthetic.txt")
	messages := localInputErrors{invalid: "invalid", open: "open failed", read: "read failed"}
	for _, tc := range []struct {
		name, start, opened, want, reason string
		failOpen, failRead                bool
		readBytes, closes                 int
	}{
		{name: "too large at stat", start: "abcd", reason: messages.invalid},
		{name: "open failure after stat", start: "abc", reason: messages.open, failOpen: true},
		{name: "at limit", start: "abc", opened: "abc", want: "abc", readBytes: 3, closes: 1},
		{name: "grew after stat", start: "abc", opened: "abcdefgh", reason: messages.read, readBytes: 4, closes: 1},
		{name: "failed while reading", start: "a", opened: "a", reason: messages.read, failRead: true, readBytes: 1, closes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.start), 0600); err != nil {
				t.Fatal(err)
			}
			fault := errors.New("fixture private I/O cause")
			probe := localInputProbe{source: strings.NewReader(tc.opened)}
			if tc.failRead {
				probe.failure = fault
			}
			opens := 0
			raw, err := readLocalInput(path, limit, messages, func(name string) (io.ReadCloser, error) {
				opens++
				if name != path {
					t.Fatalf("opened an unexpected file: %s", name)
				}
				if tc.failOpen {
					return nil, fault
				}
				return &probe, nil
			})
			wantOpens := 1
			if tc.reason == messages.invalid {
				wantOpens = 0
			}
			if opens != wantOpens || probe.bytes != tc.readBytes || probe.closes != tc.closes {
				t.Fatalf("wrong I/O after stat: opens=%d bytes=%d closes=%d", opens, probe.bytes, probe.closes)
			}
			if tc.reason != "" {
				if raw != nil || err == nil || err.Error() != tc.reason {
					t.Fatalf("partial input or private I/O error returned: %q, %v", raw, err)
				}
			} else if err != nil || string(raw) != tc.want {
				t.Fatalf("exact-limit file rejected or changed: %q, %v", raw, err)
			}
		})
	}
}

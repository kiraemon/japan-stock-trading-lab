package main

import (
	"errors"
	"io"
	"os"
)

type localInputErrors struct {
	invalid string
	open    string
	read    string
}

func openLocalInput(path string) (io.ReadCloser, error) {
	return os.Open(path)
}

func readLocalInput(path string, limit int64, messages localInputErrors, open func(string) (io.ReadCloser, error)) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New(messages.invalid)
	}
	file, err := open(path)
	if err != nil {
		return nil, errors.New(messages.open)
	}
	defer file.Close()
	// Reject a file that grew since Lstat, with no more than one extra byte read.
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errors.New(messages.read)
	}
	return raw, nil
}

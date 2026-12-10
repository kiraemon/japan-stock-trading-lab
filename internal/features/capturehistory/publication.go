package capturehistory

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type capturePublication struct {
	pattern      string
	directoryErr string
	createErr    string
	encodeErr    string
	syncErr      string
	closeErr     string
	renameErr    string
}

var historyPublication = capturePublication{
	pattern:      ".history-*.tmp",
	directoryErr: "履歴保存先を作成できません",
	createErr:    "履歴ファイルを作成できません",
	encodeErr:    "履歴JSONを生成できません",
	syncErr:      "履歴JSONを同期できません",
	closeErr:     "履歴JSONを閉じられません",
	renameErr:    "履歴JSONを確定できません",
}

var alignedPublication = capturePublication{
	pattern:      ".aligned-*.tmp",
	directoryErr: "毎分履歴の記録先を作成できません",
	createErr:    "毎分履歴の記録を作成できません",
	encodeErr:    "毎分履歴の記録を生成できません",
	syncErr:      "毎分履歴の記録を同期できません",
	closeErr:     "毎分履歴の記録を閉じられません",
	renameErr:    "毎分履歴の記録を確定できません",
}

type temporaryCaptureFile interface {
	io.WriteCloser
	Name() string
	Sync() error
}

type captureFiles struct {
	createTemp func(directory, pattern string) (temporaryCaptureFile, error)
	rename     func(source, destination string) error
}

var systemCaptureFiles = captureFiles{
	createTemp: func(directory, pattern string) (temporaryCaptureFile, error) {
		return os.CreateTemp(directory, pattern)
	},
	rename: os.Rename,
}

func (files captureFiles) publish(directory string, payload any, spec capturePublication) (string, error) {
	if os.MkdirAll(directory, 0700) != nil {
		return "", errors.New(spec.directoryErr)
	}
	f, err := files.createTemp(directory, spec.pattern)
	if err != nil {
		return "", errors.New(spec.createErr)
	}
	temporary := f.Name()
	defer os.Remove(temporary)
	if err := json.NewEncoder(f).Encode(payload); err != nil {
		f.Close()
		return "", errors.New(spec.encodeErr)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return "", errors.New(spec.syncErr)
	}
	if err := f.Close(); err != nil {
		return "", errors.New(spec.closeErr)
	}
	final := filepath.Join(directory, strings.TrimPrefix(strings.TrimSuffix(filepath.Base(temporary), ".tmp"), ".")+".json")
	if err := files.rename(temporary, final); err != nil {
		return "", fileFinalizeError(spec.renameErr, err)
	}
	return final, nil
}

// Retain the numeric cause without exposing a PathError's filenames or body.
func fileFinalizeError(message string, err error) error {
	var code syscall.Errno
	if errors.As(err, &code) {
		return fmt.Errorf("%s（OSコード=%d）", message, uint64(code))
	}
	return errors.New(message)
}

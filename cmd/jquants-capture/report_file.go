package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type captureReportFile struct {
	pattern                        string
	createErr, saveErr, publishErr error
}

var minuteReportFile = captureReportFile{
	pattern:    ".capture-*.tmp",
	createErr:  errors.New("取得データの保存を開始できません"),
	saveErr:    errors.New("取得データの保存に失敗しました"),
	publishErr: errors.New("取得ファイルを確定できません"),
}

var bulkReportFile = captureReportFile{
	pattern:    ".bulk-run-*.tmp",
	createErr:  errors.New("bulk記録を保存できません"),
	saveErr:    errors.New("bulk記録の保存が未完了です"),
	publishErr: errors.New("bulk記録を確定できません"),
}

type temporaryReportFile interface {
	io.WriteCloser
	Name() string
	Sync() error
}

func saveCaptureReport(directory string, raw []byte, report captureReportFile) (string, error) {
	return writeCaptureReport(directory, raw, report, func(dir, pattern string) (temporaryReportFile, error) {
		return os.CreateTemp(dir, pattern)
	})
}

func writeCaptureReport(directory string, raw []byte, report captureReportFile, create func(dir, pattern string) (temporaryReportFile, error)) (string, error) {
	file, err := create(directory, report.pattern)
	if err != nil {
		return "", report.createErr
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	_, writeErr := file.Write(raw)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return "", report.saveErr
	}
	base := strings.TrimPrefix(strings.TrimSuffix(filepath.Base(temporary), ".tmp"), ".")
	final := filepath.Join(directory, base+".json")
	if os.Rename(temporary, final) != nil {
		return "", report.publishErr
	}
	return final, nil
}

package main

import (
	"context"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/instanceguard"
	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsbulk"
	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantscli"
	"github.com/kiraemon/japan-stock-trading-lab/internal/jquantsrate"
)

// captureServices provides the process and provider operations used by the CLI.
// The CLI still owns validation, the order of operations, and report publication.
type captureServices struct {
	verifyExecutable func(string) (string, error)
	acquire          func(string) (release func(), err error)
	reserve          func(context.Context, string, time.Duration) (finish func(bool) error, err error)
	key              func(context.Context, string) (string, error)
	captureMinute    func(context.Context, string, string, []jquantscli.Job) ([]jquantscli.Result, jquantscli.Stats, error)
	captureBulk      func(context.Context, string, string, string, jquantsbulk.Dataset, bool, bool) (jquantsbulk.Report, error)
	publishReport    func(string, []byte, captureReportFile) (string, error)
}

const captureLockName = "Global\\JapanStockAutotrader.JQuantsCapture.v1"

func acquireCaptureLock(name string) (func(), error) {
	gate, err := instanceguard.Acquire(name)
	if err != nil {
		return nil, err
	}
	return gate.Close, nil
}

func reserveCaptureInterval(ctx context.Context, path string, maximumRun time.Duration) (func(bool) error, error) {
	lease, err := jquantsrate.Start(ctx, path, maximumRun)
	if err != nil {
		return nil, err
	}
	return lease.Finish, nil
}

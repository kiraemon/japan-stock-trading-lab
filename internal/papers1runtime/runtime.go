// Package papers1runtime connects S1 to the existing sealed paper journal and
// PUSH normalization. Live and recovery use the same reducer.
package papers1runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/s1paper"
	store "github.com/kiraemon/japan-stock-trading-lab/internal/paperrecordingv3"
)

var ErrRecovery = errors.New("S1 paper journal is incomplete or could not be verified")

type Config struct {
	Plan      s1paper.Plan
	Prior     *s1paper.Book
	PriorSeal string
	Probe     bool
	Initial   bool
}

func Decode(raw []byte, into any) error {
	if store.Unique(raw) != nil {
		return s1paper.ErrInput
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(into) != nil || d.Decode(new(any)) != io.EOF {
		return s1paper.ErrInput
	}
	return nil
}

func (c Config) engine() (*s1paper.Engine, error) {
	if c.Prior == nil && (c.PriorSeal != "" || !c.Initial && !c.Plan.Observation) || c.Prior != nil && (len(c.PriorSeal) != 64 || c.Initial) || c.Plan.Observation && (!c.Probe || c.Initial) {
		return nil, s1paper.ErrInput
	}
	e, err := s1paper.New(c.Plan, c.Prior)
	if err == nil && c.Probe {
		err = e.EnableZeroCandidateProbe()
	}
	return e, err
}

type Runtime struct {
	engine *s1paper.Engine
	writer *store.Writer
}

func Start(dir string, config Config, options store.Options) (*Runtime, error) {
	e, err := config.engine()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	w, err := store.New(dir, config.Plan.Session, s1paper.Version, raw, options)
	if err != nil {
		return nil, err
	}
	return &Runtime{engine: e, writer: w}, nil
}

func (r *Runtime) Record(f s1paper.Frame, raw []byte, now func() time.Time) error {
	var q *s1paper.Quote
	if f.Kind == "quote" {
		var err error
		q, err = quote(r.engine, raw, f.Received, f.At)
		if err != nil || q == nil {
			return err
		}
	} else if f.Kind != "tick" || len(raw) != 0 {
		return s1paper.ErrInput
	}
	seq := r.engine.Applied + 1
	payload, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := r.writer.Append(seq, f.Kind, payload, raw); err != nil {
		return err
	}
	if q != nil && now().Sub(f.At) > time.Second {
		// Preserve the durable event, but do not apply on a stalled writer.
		// The terminal's applied sequence will reject next-day carry.
		return ErrRecovery
	}
	return r.engine.Apply(seq, f, q)
}

func (r *Runtime) Stop(reason string, complete bool) (s1paper.Report, error) {
	report := r.engine.Finish()
	raw, err := json.Marshal(report)
	if err != nil {
		return report, err
	}
	unknown := r.writer.Stats().Sequence != report.Applied
	unresolved := report.Unresolved()
	_, err = r.writer.Stop(reason, store.Summary{AppliedSequence: report.Applied, Unresolved: &unresolved, StateUnknown: unknown}, raw, complete && !unknown)
	return report, err
}

type Recovered struct {
	Report s1paper.Report
	Seal   string
	Reason string
}

func Recover(dir string) (Recovered, error) {
	h, raw, headerSHA, err := store.ReadHeader(dir)
	var config Config
	if err != nil || h.Model != s1paper.Version || Decode(raw, &config) != nil || h.Session != config.Plan.Session {
		return Recovered{}, ErrRecovery
	}
	e, err := config.engine()
	if err != nil {
		return Recovered{}, err
	}
	recovered := store.Recover(dir, store.RecoverOptions{ExpectedHeaderSHA: headerSHA, Apply: func(body store.Body) error {
		var f s1paper.Frame
		if Decode(body.Event, &f) != nil || body.Kind != f.Kind {
			return ErrRecovery
		}
		var q *s1paper.Quote
		if f.Kind == "quote" {
			var err error
			q, err = quote(e, body.Raw, f.Received, f.At)
			if err != nil || q == nil {
				return ErrRecovery
			}
		} else if len(body.Raw) > 0 {
			return ErrRecovery
		}
		return e.Apply(body.Sequence, f, q)
	}})
	t := recovered.Terminal
	if recovered.Issue != "" || !recovered.StorageSealed || t == nil || t.Summary.StateUnknown || t.Summary.AppliedSequence != e.Applied || e.Applied == 0 {
		return Recovered{}, ErrRecovery
	}
	switch t.Reason {
	case "session_finished", "no_candidates", "probe_complete", "probe_no_frames", "operator_stop", "push_disconnected", "push_no_frame_timeout":
	case "owner_unavailable", "setup_unconfirmed", "push_open_failed", "setup_expired":
		if e.Applied != 1 || e.QuoteFrames != 0 {
			return Recovered{}, ErrRecovery
		}
	default:
		return Recovered{}, ErrRecovery
	}
	report := e.Finish()
	want, err := json.Marshal(report)
	if err != nil || !bytes.Equal(want, t.Snapshot) || t.Summary.Unresolved == nil || *t.Summary.Unresolved != report.Unresolved() {
		return Recovered{}, ErrRecovery
	}
	return Recovered{Report: report, Seal: store.Hash([]byte(headerSHA + recovered.LastRecord + t.SnapshotSHA)), Reason: t.Reason}, nil
}

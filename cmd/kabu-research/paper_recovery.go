package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kiraemon/japan-stock-trading-lab/internal/features/papertrade"
	"github.com/kiraemon/japan-stock-trading-lab/internal/paperrecordingv3"
)

const paperRecoveryVersion = "synthetic-paper-recovery-v1"
const paperRecoveryCheckpoint = "checkpoint.json"
const paperRecoveryFileLimit = 64 << 10
const paperRecoveryAttemptLimit = 64

type paperRecoveryReceipt struct {
	Version          string                     `json:"version"`
	PreviousSHA256   string                     `json:"previous_sha256"`
	Request          papertrade.RecoveryRequest `json:"request"`
	Result           papertrade.RecoveryResult  `json:"result"`
	CheckpointSHA256 string                     `json:"checkpoint_sha256"`
}

type paperRecoveryHistory struct {
	ledger    *papertrade.Simulator
	sessionID string
	head      string
	receipts  map[string]paperRecoveryReceipt
}

func runPaperRecovery(args []string, out io.Writer) error {
	return runPaperRecoveryWithFixture(args, out, papertrade.StartRecoveryDemo)
}

func runPaperRecoveryWithFixture(args []string, out io.Writer, newFixture func() (*papertrade.Simulator, error)) error {
	fs := flag.NewFlagSet("paper-recovery", flag.ContinueOnError)
	fs.SetOutput(out)
	dir := fs.String("dir", "", "合成試験の記録フォルダ")
	evidenceDir := fs.String("evidence-dir", "", "確定位置の別保存先（省略すると記録フォルダ名に.evidenceを付けた場所）")
	requestPath := fs.String("request", "", "applyで処理する合成操作JSON")
	fs.Usage = func() {
		fmt.Fprintln(out, "paper-recovery -dir <folder> [-evidence-dir <folder>] [-request <file>] prepare|inspect|apply")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *dir == "" || fs.NArg() != 1 {
		return errors.New("復旧操作と記録フォルダを指定してください")
	}
	if *evidenceDir == "" {
		*evidenceDir = filepath.Clean(*dir) + ".evidence"
	}
	action := fs.Arg(0)
	if (action == "apply") != (*requestPath != "") {
		return errors.New("-request は apply のときに指定してください")
	}
	switch action {
	case "prepare":
		ledger, err := newFixture()
		if err != nil {
			return err
		}
		checkpoint, err := ledger.Checkpoint()
		if err != nil {
			return err
		}
		if err := preparePaperRecoveryFiles(*dir, *evidenceDir, checkpoint); err != nil {
			return err
		}
		return printPaperRecovery(out, action, ledger.Snapshot(), nil, false)
	case "inspect", "apply":
		history, err := loadPaperRecovery(*dir, newFixture)
		if err != nil {
			return err
		}
		if action == "inspect" {
			if reason := verifyPaperRecoveryEvidence(*dir, *evidenceDir, history); reason != "" {
				state := history.ledger.Snapshot()
				_, err := fmt.Fprintf(out, "synthetic=true action=inspect open_quantity=unknown position_known=false reconciliation_required=true new_entries_halted=true evidence_verified=false prefix_quantity=%d prefix_operations=%d reason=%s\n",
					state.OpenQuantity, len(history.receipts), reason)
				return err
			}
			return printPaperRecovery(out, action, history.ledger.Snapshot(), nil, false)
		}
		return applyPaperRecovery(*dir, *evidenceDir, *requestPath, history, out)
	default:
		return errors.New("復旧操作は prepare / inspect / apply を指定してください")
	}
}

func applyPaperRecovery(dir, evidenceDir, requestPath string, history *paperRecoveryHistory, out io.Writer) error {
	return applyPaperRecoveryWithPublisher(dir, evidenceDir, requestPath, history, out, publishPaperRecoveryEvidence)
}

func applyPaperRecoveryWithPublisher(dir, evidenceDir, requestPath string, history *paperRecoveryHistory, out io.Writer, publishHead func(dir, sessionID string, sequence int, head string) error) error {
	if reason := verifyPaperRecoveryEvidence(dir, evidenceDir, history); reason != "" {
		return fmt.Errorf("確定位置と照合できないため復旧操作を停止します (%s)", reason)
	}
	raw, err := readPaperRecoveryFile(requestPath)
	var request papertrade.RecoveryRequest
	if err != nil || decodePaperRecovery(raw, &request) != nil {
		return errors.New("復旧操作JSONの形式を確認してください")
	}
	if err := request.Validate(); err != nil {
		return err
	}
	receipt, reused := history.receipts[request.ID]
	if reused {
		before, _ := json.Marshal(receipt.Request)
		after, _ := json.Marshal(request)
		if !bytes.Equal(before, after) {
			return errors.New("同じ復旧操作IDに異なる入力が指定されました")
		}
	} else {
		if len(history.receipts) >= paperRecoveryAttemptLimit {
			return errors.New("合成復旧の操作件数上限に達しました")
		}
		var err error
		receipt, raw, err = recoveryReceipt(history.ledger, history.head, request)
		if err != nil {
			return err
		}
		sequence := len(history.receipts) + 1
		if err := publishPaperRecoveryFile(dir, recoveryReceiptName(sequence), raw); err != nil {
			return err
		}
		// A crash or failed write between these publications leaves a mismatch.
		// Until both agree, a new invocation cannot publish another operation.
		if err := publishHead(evidenceDir, history.sessionID, sequence, hash(raw)); err != nil {
			return fmt.Errorf("復旧操作の確定位置を保存できません: %w", err)
		}
	}
	if err := printPaperRecovery(out, "apply", history.ledger.Snapshot(), &receipt, reused); err != nil {
		return err
	}
	if !receipt.Result.Accepted {
		return errors.New("復旧操作を拒否しました")
	}
	return nil
}

func loadPaperRecovery(dir string, newFixture func() (*papertrade.Simulator, error)) (*paperRecoveryHistory, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, errors.New("復旧試験フォルダを確認してください")
	}
	raw, err := readPaperRecoveryFile(filepath.Join(dir, paperRecoveryCheckpoint))
	if err != nil {
		return nil, errors.New("復旧の元チェックポイントを読み取れません")
	}
	ledger, err := papertrade.Restore(raw)
	if err != nil {
		return nil, err
	}
	// Recovery v1 accepts only the stopped synthetic case created by prepare.
	fixture, err := newFixture()
	if err != nil {
		return nil, err
	}
	expected, err := fixture.Checkpoint()
	if err != nil || !bytes.Equal(raw, expected) {
		return nil, errors.New("停止済みの合成復旧チェックポイントと一致しません")
	}
	sessionID, head, err := readPaperRecoverySession(dir, hash(raw))
	if err != nil {
		return nil, err
	}
	attempts, err := listPaperRecoveryAttempts(dir)
	if err != nil {
		return nil, err
	}
	history := &paperRecoveryHistory{ledger: ledger, sessionID: sessionID, head: head, receipts: map[string]paperRecoveryReceipt{}}
	for sequence := 1; sequence <= len(attempts); sequence++ {
		name, exists := attempts[sequence]
		if !exists {
			return nil, errors.New("復旧操作の記録が連続していません")
		}
		raw, err := readPaperRecoveryFile(filepath.Join(dir, name))
		var stored paperRecoveryReceipt
		if err != nil || decodePaperRecovery(raw, &stored) != nil || stored.PreviousSHA256 != history.head {
			return nil, errors.New("復旧操作の記録を検証できません")
		}
		if _, duplicate := history.receipts[stored.Request.ID]; duplicate {
			return nil, errors.New("復旧操作の記録に重複IDがあります")
		}
		receipt, replayed, err := recoveryReceipt(ledger, history.head, stored.Request)
		if err != nil || !bytes.Equal(raw, replayed) {
			return nil, errors.New("復旧操作を再生した結果が保存記録と一致しません")
		}
		history.receipts[receipt.Request.ID] = receipt
		history.head = hash(raw)
	}
	return history, nil
}

func recoveryReceipt(ledger *papertrade.Simulator, previous string, request papertrade.RecoveryRequest) (paperRecoveryReceipt, []byte, error) {
	result, err := ledger.ApplyRecovery(request)
	if err != nil {
		return paperRecoveryReceipt{}, nil, err
	}
	checkpoint, err := ledger.Checkpoint()
	if err != nil {
		return paperRecoveryReceipt{}, nil, err
	}
	receipt := paperRecoveryReceipt{
		Version: paperRecoveryVersion, PreviousSHA256: previous, Request: request,
		Result: result, CheckpointSHA256: hash(checkpoint),
	}
	raw, err := json.Marshal(receipt)
	return receipt, raw, err
}

func listPaperRecoveryAttempts(dir string) (map[int]string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, errors.New("復旧操作の記録を列挙できません")
	}
	defer f.Close()
	const directoryLimit = paperRecoveryAttemptLimit + 32
	files, err := f.ReadDir(directoryLimit + 1)
	if (err != nil && !errors.Is(err, io.EOF)) || len(files) > directoryLimit {
		return nil, errors.New("復旧操作の記録数を確認してください")
	}
	attempts := make(map[int]string)
	for _, file := range files {
		name := file.Name()
		if !strings.HasPrefix(name, "attempt-") {
			continue
		}
		number := strings.TrimSuffix(strings.TrimPrefix(name, "attempt-"), ".json")
		sequence, err := strconv.Atoi(number)
		if err != nil || sequence < 1 || sequence > paperRecoveryAttemptLimit || name != recoveryReceiptName(sequence) {
			return nil, errors.New("復旧操作の記録名が不正です")
		}
		attempts[sequence] = name
	}
	return attempts, nil
}

func recoveryReceiptName(sequence int) string {
	return fmt.Sprintf("attempt-%03d.json", sequence)
}

func readPaperRecoveryFile(path string) ([]byte, error) {
	return readLocalInput(path, paperRecoveryFileLimit, localInputErrors{
		invalid: "合成復旧の入力には64KiB以内の通常ファイルを指定してください",
		open:    "合成復旧の入力を開けません",
		read:    "合成復旧の入力を読み取れません",
	}, openLocalInput)
}

func decodePaperRecovery(raw []byte, value any) error {
	if err := paperrecordingv3.Unique(raw); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(value)
}

// Publish only after writing and syncing the bytes. The hard link claims the
// name without replacing an earlier receipt if two processes start together.
func publishPaperRecoveryFile(dir, name string, raw []byte) error {
	return publishPaperRecoveryFileWithTemp(dir, name, raw, func(dir, pattern string) (researchTempFile, error) {
		return os.CreateTemp(dir, pattern)
	})
}

func publishPaperRecoveryFileWithTemp(dir, name string, raw []byte, createTemp func(string, string) (researchTempFile, error)) error {
	f, err := createTemp(dir, ".paper-recovery-*")
	if err != nil {
		return errors.New("復旧記録を作成できません")
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(raw)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return errors.New("復旧記録を同期できません")
	}
	if err := os.Link(f.Name(), filepath.Join(dir, name)); err != nil {
		return errors.New("復旧記録を確定できません。並行実行や保存先を確認してください")
	}
	return nil
}

func printPaperRecovery(out io.Writer, action string, state papertrade.Snapshot, receipt *paperRecoveryReceipt, reused bool) error {
	fills := []string{}
	for _, record := range state.Records {
		if record.Event.Kind == "fill" && record.Outcome.Accepted && !record.Outcome.Duplicate {
			fills = append(fills, record.Event.ID)
		}
	}
	if receipt != nil {
		var filled int64
		if receipt.Result.Fill != nil {
			filled = receipt.Result.Fill.Delta
		}
		if _, err := fmt.Fprintf(out, "request_id=%s accepted=%t duplicate=%t receipt_reused=%t virtual_fill=%d reason=%s\n",
			receipt.Request.ID, receipt.Result.Accepted, receipt.Result.Duplicate, reused, filled, receipt.Result.Reason); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(out, "synthetic=true action=%s open_quantity=%d position_known=%t reconciliation_required=%t new_entries_halted=%t active_orders=%d processed_fills=%s evidence_verified=true\n",
		action, state.OpenQuantity, state.PositionKnown, state.ReconcileRequired, state.Halted, state.ActiveOrders, strings.Join(fills, ","))
	return err
}

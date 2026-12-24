// Package runner 示範同一份業務程式只換來源設定，即可使用模型、外部 Agent 或 Corgi。
// 選用哪個來源、任務保存與業務核對都由消費端決定。
package runner

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/runner"
)

// Store 由消費端實作，以 MessageID 為鍵更新同一筆紀錄。Rudy 不保存任務。
type Store interface {
	Save(ctx context.Context, record rudy.TaskRecord) error
}

// Report 是業務成果，三種來源共用同一份結構。
type Report struct {
	Summary     string   `json:"summary"`
	EvidenceIDs []string `json:"evidenceIds"`
}

var schema = json.RawMessage(`{"type":"object","required":["summary","evidenceIds"],"properties":{
	"summary":{"type":"string","minLength":1},"evidenceIds":{"type":"array","items":{"type":"string"}}}}`)

// ErrUnusable 表示工作已結束，但沒有可採用的成果。
var ErrUnusable = errors.New("no usable report")

// Job 的 MessageID 須在送件前固定。Notes 為 JSON，指示也放在其中，才能符合 Corgi 的業務契約。
type Job struct {
	RequestID string
	MessageID string
	Notes     json.RawMessage
}

// Summarize 送出一次工作並等待成果。show 為 nil 時不使用串流。
func Summarize(ctx context.Context, source rudy.Source, store Store, job Job, show func(context.Context, rudy.Event) error) (Report, error) {
	// 尚未收到回覆前只能視為結果不明，不可記為未送出。
	record := rudy.TaskRecord{RequestID: job.RequestID, SourceID: source.ID, SourceVersion: source.Version,
		MessageID: job.MessageID, Status: rudy.StatusUnknown}
	if err := store.Save(ctx, record); err != nil {
		return Report{}, err
	}
	req := rudy.Request{RequestID: job.RequestID, MessageID: job.MessageID, Input: rudy.Input{JSON: job.Notes}, OutputSchema: schema}
	result, err := runner.Runner{}.Run(ctx, source, req, rudy.RunOptions{OnTask: store.Save, OnEvent: show})
	// 模型與立即訊息沒有任務，只更新狀態。
	record.Status = result.Status
	if result.Task != nil {
		record = *result.Task
	}
	// 發生錯誤也要保存，之後由 Resume 接續，不重送。
	if err := errors.Join(err, save(ctx, store, record)); err != nil {
		return Report{}, err
	}
	return decode(result)
}

// Resume 以保存的紀錄接續原任務，用於程序重啟或等待中斷後，不會重新送件。
// source 須為原來源，呼叫前由消費端核對當下的授權。
func Resume(ctx context.Context, source rudy.Source, store Store, record rudy.TaskRecord) (Report, error) {
	var client interface {
		Recover(context.Context, rudy.TaskRecord) (rudy.Result, error)
		Wait(context.Context, rudy.TaskRecord) (rudy.Result, error)
	}
	var err error
	switch source.Kind {
	case rudy.SourceAgent:
		client, err = agent.New(source)
	case rudy.SourceCorgi:
		client, err = corgi.New(source)
	default:
		// 模型沒有可查回的任務，是否再推論由消費端決定。
		return Report{}, rudy.UnknownOutcome
	}
	if err != nil {
		return Report{}, err
	}
	// 沒有任務識別碼時，Corgi 依訊息識別碼查回，外部 Agent 則須由人員確認。
	// 紀錄只有送件前的內容時沒有目標，查回前先保存目標的做法見 examples/corgi。
	result, err := client.Recover(ctx, record)
	if err == nil && result.Status == rudy.StatusAccepted {
		if err := save(ctx, store, *result.Task); err != nil {
			return Report{}, err
		}
		result, err = client.Wait(ctx, *result.Task)
	}
	if err := errors.Join(err, save(ctx, store, *result.Task)); err != nil {
		return Report{}, err
	}
	// 紀錄不含 Schema，依紀錄取得的成果須自行驗證。回條結果也不會成為錯誤。
	if result, err = rudy.VerifyOutput(result, schema); err != nil {
		return Report{}, err
	}
	if source.Kind == rudy.SourceCorgi && result.Verification.Receipt.Status != rudy.Verified {
		return Report{}, rudy.VerificationFailed
	}
	return decode(result)
}

// decode 取出成果。來源確認的失敗、取消與拒絕不附錯誤，須檢查狀態。
// 證據是否存在、使用者是否有權讀取，仍由消費端另行核對。
func decode(result rudy.Result) (Report, error) {
	if result.Status != rudy.StatusCompleted {
		return Report{}, ErrUnusable
	}
	var report Report
	err := json.Unmarshal(result.Data, &report)
	return report, err
}

// save 在呼叫端取消後仍要寫入已確認的紀錄。
func save(ctx context.Context, store Store, record rudy.TaskRecord) error {
	return store.Save(context.WithoutCancel(ctx), record)
}

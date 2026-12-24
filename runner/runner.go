// Package runner 依來源種類組裝模型、外部 Agent 與 Corgi，提供統一的執行與來源管理。
// 選路、備援、任務保存與業務核對由消費端決定。只使用單一管道時可直接引用該管道的套件。
package runner

import (
	"context"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
	"github.com/kywk/rudy/corgi"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/telemetry"
	"github.com/kywk/rudy/model"
)

// Runner 實作 rudy.Runner，不保留來源或憑證。零值可用，可並行使用。
type Runner struct{}

var _ rudy.Runner = Runner{}

// Candidate 是探索所得的模型、Agent 或發布目標。列出不代表已核對或有權使用。
type Candidate struct {
	ID        string // 模型識別碼、Agent 名稱或 Corgi 發布別名。
	Status    string // Corgi 的目標狀態原文，其他管道為空值。
	Available bool   // 目前可接新工作。
}

// Run 對指定來源執行一次工作並等待最終結果，至多送出一次。
// 外部 Agent 回報完成卻沒有附上成果時，保存任務後查件一次。查件失敗時仍為 completed。
// 錯誤為 nil 且 Status 為 completed 時，成果符合 OutputSchema 與回條政策。
// 取得錯誤時仍須檢查 Status 與 Task，已完成但驗證失敗的工作不可據此重送。
func (Runner) Run(ctx context.Context, source rudy.Source, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	op := telemetry.Start(ctx, source, "run")
	result, err := run(ctx, op, source, req, opts)
	op.End(req.RequestID, result, err)
	return result, err
}

// CheckConnection 核對連線與身分，不推論、不派工、不建立子專案。
func (Runner) CheckConnection(ctx context.Context, source rudy.Source) error {
	var client interface{ CheckConnection(context.Context) error }
	var err error
	switch source.Kind {
	case rudy.SourceAgent:
		client, err = agent.New(source)
	case rudy.SourceCorgi:
		client, err = corgi.New(source)
	default:
		client, err = model.New(source)
	}
	if err != nil {
		return err
	}
	return client.CheckConnection(ctx)
}

// Discover 列出來源可探索的對象，不推論、不派工。
func (Runner) Discover(ctx context.Context, source rudy.Source) ([]Candidate, error) {
	switch source.Kind {
	case rudy.SourceAgent:
		client, err := agent.New(source)
		if err != nil {
			return nil, err
		}
		card, err := client.Discover(ctx)
		if err != nil {
			return nil, err
		}
		return []Candidate{{ID: card.Name, Available: true}}, nil
	case rudy.SourceCorgi:
		client, err := corgi.New(source)
		if err != nil {
			return nil, err
		}
		directory, err := client.Discover(ctx)
		if err != nil {
			return nil, err
		}
		found := make([]Candidate, len(directory.Agents))
		for i, a := range directory.Agents {
			found[i] = Candidate{ID: a.Alias, Status: a.Status, Available: a.Status == "available"}
		}
		return found, nil
	}
	client, err := model.New(source)
	if err != nil {
		return nil, err
	}
	models, err := client.Discover(ctx)
	if err != nil {
		return nil, err
	}
	found := make([]Candidate, len(models))
	for i, m := range models {
		found[i] = Candidate{ID: m.ID, Available: true}
	}
	return found, nil
}

// Capabilities 回傳來源的能力。模型為消費端宣告的內容，不連線。
// Agent 與 Corgi 依核對後的名片，目前只回報串流。
func (Runner) Capabilities(ctx context.Context, source rudy.Source) ([]rudy.Capability, error) {
	streaming := false
	switch source.Kind {
	case rudy.SourceAgent:
		client, err := agent.New(source)
		if err != nil {
			return nil, err
		}
		card, err := client.Discover(ctx)
		if err != nil {
			return nil, err
		}
		streaming = card.Streaming
	case rudy.SourceCorgi:
		client, err := corgi.New(source)
		if err != nil {
			return nil, err
		}
		resolved, err := client.Resolve(ctx)
		if err != nil {
			return nil, err
		}
		streaming = resolved.Card.Streaming
	default:
		client, err := model.New(source)
		if err != nil {
			return nil, err
		}
		return client.Capabilities(), nil
	}
	if !streaming {
		return nil, nil
	}
	return []rudy.Capability{rudy.CapabilityStreaming}, nil
}

// Probe 送出一次實際測試請求，可能產生費用。只支援模型，
// Agent 與 Corgi 沒有標準的試跑，回報 UnsupportedCapability 且不連線。
func (Runner) Probe(ctx context.Context, source rudy.Source) (rudy.Result, error) {
	result := a2a.NewResult(rudy.StatusNotSent)
	if err := source.Validate(); err != nil {
		return result, err
	}
	if source.Kind == rudy.SourceAgent || source.Kind == rudy.SourceCorgi {
		return result, &rudy.Error{Kind: rudy.UnsupportedCapability, Reason: "source has no probe"}
	}
	client, err := model.New(source)
	if err != nil {
		return result, err
	}
	reply, err := client.Probe(ctx)
	return reply.Result, err
}

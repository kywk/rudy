// Package runner 依來源種類組裝模型、外部 Agent 與 Corgi，提供統一的執行與來源管理。
// 選路、備援、任務保存與業務核對由消費端決定。只使用單一管道時可直接引用該管道的套件。
package runner

import (
	"context"

	"github.com/kywk/rudy"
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
// 錯誤為 nil 且 Status 為 completed 時，成果符合 OutputSchema 與回條政策。
// 取得錯誤時仍須檢查 Status 與 Task，已完成但驗證失敗的工作不可據此重送。
func (Runner) Run(ctx context.Context, source rudy.Source, req rudy.Request, opts rudy.RunOptions) (rudy.Result, error) {
	panic("not implemented")
}

// CheckConnection 核對連線與身分，不推論、不派工、不建立子專案。
func (Runner) CheckConnection(ctx context.Context, source rudy.Source) error {
	panic("not implemented")
}

// Discover 列出來源可探索的對象，不推論、不派工。
func (Runner) Discover(ctx context.Context, source rudy.Source) ([]Candidate, error) {
	panic("not implemented")
}

// Capabilities 回傳來源的能力。模型為消費端宣告的內容，不連線。
// Agent 與 Corgi 依核對後的名片，目前只回報串流。
func (Runner) Capabilities(ctx context.Context, source rudy.Source) ([]rudy.Capability, error) {
	panic("not implemented")
}

// Probe 送出一次實際測試請求，可能產生費用。只支援模型，
// Agent 與 Corgi 沒有標準的試跑，回報 UnsupportedCapability 且不連線。
func (Runner) Probe(ctx context.Context, source rudy.Source) (rudy.Result, error) {
	panic("not implemented")
}

// Package contract 示範消費端如何注入 Runner 與任務保存回呼。
// 本範例不建立連線，也不提供實際 Runner。
package contract

import (
	"context"
	"errors"

	"github.com/kywk/rudy"
)

// Analyze 使用同一份業務輸入呼叫任一相容來源。
// 呼叫端在送件前保存原訊息識別碼，取得結果後另行核對授權與內容。
func Analyze(ctx context.Context, runner rudy.Runner, source rudy.Source,
	requestID, messageID string,
	save func(context.Context, rudy.TaskRecord) error,
	observe func(context.Context, rudy.Event) error) (rudy.Result, error) {
	req := rudy.Request{
		RequestID: requestID, MessageID: messageID,
		Instruction:  "摘要合成報告",
		Input:        rudy.Input{JSON: []byte(`{"count":3}`)},
		OutputSchema: []byte(`{"type":"object","required":["summary"],"properties":{"summary":{"type":"string"}}}`),
	}
	return runner.Run(ctx, source, req, rudy.RunOptions{OnTask: save, OnEvent: observe})
}

// UnconfirmedSend 辨識送件逾時或受理不明的案例。回傳 false 也不代表可重送。
func UnconfirmedSend(result rudy.Result, err error) bool {
	return result.Status == rudy.StatusUnknown && result.TaskID == "" &&
		(errors.Is(err, rudy.UnknownOutcome) || errors.Is(err, rudy.Timeout))
}

// Sources 示範三種可供 Analyze 選用的合成來源，實際選路由產品決定。
func Sources() []rudy.Source {
	return []rudy.Source{
		{ID: "model", Version: "1", Kind: rudy.SourceModel, Endpoint: "https://model.example.com/v1", Protocol: rudy.Responses, Model: "sample"},
		{ID: "agent", Version: "1", Kind: rudy.SourceAgent, Endpoint: "https://agent.example.com/a2a", Protocol: rudy.A2AHTTPJSON, ReceiptPolicy: rudy.ReceiptIfPresent},
		{ID: "gateway", Version: "12", Kind: rudy.SourceCorgi, Endpoint: "https://gateway.example.com", Corgi: &rudy.CorgiConfig{ProjectID: "sample", Alias: "summary"}, ReceiptPolicy: rudy.ReceiptRequired},
	}
}

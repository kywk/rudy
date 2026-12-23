// Package agent 示範消費端如何保存 A2A 任務紀錄、接續中斷的任務，以及取消任務。
// 本範例不建立連線，用戶端由呼叫端以 agent.New 建立後傳入。
package agent

import (
	"context"
	"errors"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/agent"
)

// Store 由消費端實作，以 MessageID 為鍵更新同一筆紀錄。Rudy 不保存任務。
type Store interface {
	Save(ctx context.Context, record rudy.TaskRecord) error
}

// Run 送出一次工作並等到結束。送件前先保存，程序中斷後才知道這筆工作可能已送出。
// source 須為建立 client 時使用的設定，show 收到的事件可能含業務內容。
func Run(ctx context.Context, client *agent.Client, source rudy.Source, store Store, req rudy.Request, show func(context.Context, rudy.Event) error) (rudy.Result, error) {
	// 尚未收到回覆前只能視為結果不明，不可記為未送出。
	pending := rudy.TaskRecord{RequestID: req.RequestID, SourceID: source.ID, SourceVersion: source.Version,
		MessageID: req.MessageID, Status: rudy.StatusUnknown}
	if err := store.Save(ctx, pending); err != nil {
		return rudy.Result{Status: rudy.StatusNotSent}, err
	}

	// OnTask 在任何事件之前保存任務識別碼，之後斷線仍可查回。
	result, err := client.Stream(ctx, req, rudy.RunOptions{OnTask: store.Save, OnEvent: show})
	if result.Task == nil {
		// 立即訊息或確定未送出，沒有任務可追蹤。
		pending.Status = result.Status
		return result, errors.Join(err, save(ctx, store, pending))
	}
	if saved := save(ctx, store, *result.Task); saved != nil {
		return result, errors.Join(err, saved)
	}
	if ctx.Err() == nil && result.TaskID != "" && interrupted(err) {
		return Resume(ctx, client, store, *result.Task)
	}
	// 沒有任務識別碼且符合 UnknownOutcome 時，A2A 無法查回。交由人員確認，不重送。
	return result, err
}

// Resume 以保存的紀錄接續原任務，也用於程序重啟後。不會重新送件。
// 呼叫前由消費端核對當下的授權。
func Resume(ctx context.Context, client *agent.Client, store Store, record rudy.TaskRecord) (rudy.Result, error) {
	// 先查一次並保存，再等待結束。
	result, err := client.Get(ctx, record)
	if err == nil && result.Status == rudy.StatusAccepted {
		if err := save(ctx, store, *result.Task); err != nil {
			return result, err
		}
		result, err = client.Wait(ctx, *result.Task)
	}
	return result, errors.Join(err, save(ctx, store, *result.Task))
}

// Stop 要求取消一次。結果不明時先查件，不直接再送取消。
// 回傳成功也不代表程序已停止，須看 Task.Stop 的證據。
func Stop(ctx context.Context, client *agent.Client, store Store, record rudy.TaskRecord) (rudy.Result, error) {
	result, err := client.Cancel(ctx, record)
	if errors.Is(err, rudy.UnknownOutcome) && ctx.Err() == nil {
		result, err = client.Get(ctx, *result.Task)
	}
	return result, errors.Join(err, save(ctx, store, *result.Task))
}

// interrupted 只涵蓋連線中斷與逾時。需要人工介入、格式錯誤或回呼失敗不自動接續。
func interrupted(err error) bool {
	return errors.Is(err, rudy.Unavailable) || errors.Is(err, rudy.Timeout)
}

// save 在呼叫端取消後仍要寫入已確認的紀錄。
func save(ctx context.Context, store Store, record rudy.TaskRecord) error {
	return store.Save(context.WithoutCancel(ctx), record)
}

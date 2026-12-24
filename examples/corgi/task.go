package corgi

import (
	"context"
	"errors"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/corgi"
)

// TaskStore 由消費端實作，以 MessageID 為鍵更新同一筆紀錄。Rudy 不保存任務。
type TaskStore interface {
	Save(ctx context.Context, record rudy.TaskRecord) error
}

// Run 送出一次工作並等到結束。source 須為建立 client 時使用的設定。
// 送件前先保存目標與訊息識別碼，程序中斷後才能查回。
func Run(ctx context.Context, client *corgi.Client, source rudy.Source, store TaskStore, req rudy.Request) (rudy.Result, error) {
	resolved, err := client.Resolve(ctx)
	if err != nil {
		return rudy.Result{Status: rudy.StatusNotSent}, err
	}
	// 尚未收到回覆前只能視為結果不明，不可記為未送出。
	pending := rudy.TaskRecord{RequestID: req.RequestID, SourceID: source.ID, SourceVersion: source.Version,
		Target: resolved.Target, MessageID: req.MessageID, Status: rudy.StatusUnknown}
	if err := store.Save(ctx, pending); err != nil {
		return rudy.Result{Status: rudy.StatusNotSent}, err
	}
	result, err := client.Send(ctx, req)
	if result.Task == nil {
		// 確定未送出，沒有任務可追蹤。
		pending.Status = result.Status
		return result, errors.Join(err, save(ctx, store, pending))
	}
	if saved := save(ctx, store, *result.Task); saved != nil {
		return result, errors.Join(err, saved)
	}
	if ctx.Err() == nil && (result.Status == rudy.StatusUnknown || err == nil && result.Status == rudy.StatusAccepted) {
		return Resume(ctx, client, store, *result.Task)
	}
	return result, err
}

// Resume 以保存的紀錄接續原任務，也用於程序重啟後。不會重新送件，別名暫停時仍可使用。
// 查無任務時狀態仍為 unknown，不代表未受理，交由人員確認，不據此重送。
func Resume(ctx context.Context, client *corgi.Client, store TaskStore, record rudy.TaskRecord) (rudy.Result, error) {
	// 沒有任務識別碼時依訊息識別碼查回，先保存再等待。
	result, err := client.Recover(ctx, record)
	if err == nil && result.Status == rudy.StatusAccepted {
		if err := save(ctx, store, *result.Task); err != nil {
			return result, err
		}
		result, err = client.Wait(ctx, *result.Task)
	}
	// 採用成果前另須確認 Verification，completed 不代表回條有效。
	return result, errors.Join(err, save(ctx, store, *result.Task))
}

// Stop 要求取消一次，再查詢停止證據。未確認的欄位為 nil，可用回傳的紀錄再呼叫 client.ConfirmStop。
func Stop(ctx context.Context, client *corgi.Client, store TaskStore, record rudy.TaskRecord) (rudy.TaskRecord, error) {
	result, err := client.Cancel(ctx, record)
	record = *result.Task
	if ctx.Err() == nil && (err == nil || errors.Is(err, rudy.UnknownOutcome)) {
		// 取消結果不明時也以查件為準，不直接再送取消。
		record, err = client.CheckStatus(ctx, record)
	}
	return record, errors.Join(err, save(ctx, store, record))
}

// save 在呼叫端取消後仍要寫入已確認的紀錄。
func save(ctx context.Context, store TaskStore, record rudy.TaskRecord) error {
	return store.Save(context.WithoutCancel(ctx), record)
}

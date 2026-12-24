// Package corgi 示範消費端如何確認工作區的子專案、必要時建立，再核對可派工的目標，
// 以及如何保存受管任務並在中斷後接續。
// 本範例不建立連線，用戶端由呼叫端以 corgi.New 建立後傳入，來源須指定母專案與外部識別碼。
package corgi

import (
	"context"

	"github.com/kywk/rudy/corgi"
)

// Store 由消費端實作，保存單一工作區的建立意圖與子專案對應。
type Store interface {
	// Intent 回傳已保存的建立意圖，沒有時先產生並保存。重試須取得相同的鍵與名稱。
	Intent(ctx context.Context) (corgi.SubprojectRequest, error)
	Link(ctx context.Context, sub corgi.Subproject) error
}

// Prepare 在使用者明確啟用工作區時呼叫，回傳可接新工作的目標。
func Prepare(ctx context.Context, client *corgi.Client, store Store) (corgi.Resolved, error) {
	sub, found, err := client.FindSubproject(ctx)
	if err != nil {
		return corgi.Resolved{}, err
	}
	if !found {
		req, err := store.Intent(ctx)
		if err != nil {
			return corgi.Resolved{}, err
		}
		// 錯誤符合 rudy.UnknownOutcome 時可能已建立。下次呼叫會先查回，並沿用保存的意圖。
		if sub, err = client.EnsureSubproject(ctx, req); err != nil {
			return corgi.Resolved{}, err
		}
	}
	if err := store.Link(ctx, sub); err != nil {
		return corgi.Resolved{}, err
	}
	// 新子專案可能還沒有可用的發布目標。失敗時不改用母專案，待管理員設定後再試。
	return client.Resolve(ctx)
}

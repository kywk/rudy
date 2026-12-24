package corgi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/retry"
	sdk "github.com/whippet/corgi/sdks/go"
)

const (
	statusArchived  = "ARCHIVED"
	statusSuspended = "SUSPENDED"
)

// project 回傳執行時使用的正式專案。子專案不可用時不改用母專案。
func (c *Client) project(ctx context.Context) (string, error) {
	if c.config.ProjectID != "" {
		return c.config.ProjectID, nil
	}
	sub, found, err := c.find(ctx)
	switch {
	case err != nil:
		return "", err
	case !found:
		return "", failure(rudy.InvalidRequest, CodeSubprojectNotFound)
	case sub.Status == statusArchived:
		return "", failure(rudy.Unavailable, CodeSubprojectArchived)
	case sub.Status == statusSuspended:
		return "", failure(rudy.Unavailable, CodeSubprojectSuspended)
	}
	return sub.ID, nil
}

// find 讀完所有頁並逐一核對，才能確認子專案唯一或不存在。
func (c *Client) find(ctx context.Context) (Subproject, bool, error) {
	if c.config.ProjectID != "" {
		return Subproject{}, false, failure(rudy.InvalidRequest, "")
	}
	var match Subproject
	err := pages(func(cursor string) (string, error) {
		query := url.Values{"externalProjectId": {c.config.ExternalProjectID}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		var page sdk.Object
		ex, err := c.call(ctx, retry.Discover, func(ctx context.Context) (err error) {
			page, err = c.api.ListSubprojects(ctx, c.config.ParentProjectID, query)
			return err
		})
		if err != nil {
			return "", err
		}
		items, ok := page["subprojects"].([]any)
		next, valid := text(page, "nextCursor")
		if !ok || !valid {
			return "", ex.fail(rudy.InvalidResponse)
		}
		for _, item := range items {
			fields, _ := item.(map[string]any)
			sub, kind := c.verify(fields)
			if kind == 0 && match.ID != "" && match.ID != sub.ID {
				kind = rudy.InvalidResponse
			}
			if kind != 0 {
				return "", ex.fail(kind)
			}
			match = sub
		}
		return next, nil
	})
	if err != nil {
		return Subproject{}, false, err
	}
	return match, match.ID != "", nil
}

// text 取出字串欄位。缺少或為 null 時是空字串，其他型別不接受。
func text(fields map[string]any, key string) (string, bool) {
	value, ok := fields[key].(string)
	return value, ok || fields[key] == nil
}

// verify 核對回覆的子專案屬於設定的母專案與外部識別碼，通過時分類為零。
func (c *Client) verify(fields map[string]any) (Subproject, rudy.ErrorKind) {
	var sub Subproject
	for key, field := range map[string]*string{"id": &sub.ID, "parentProjectId": &sub.ParentID,
		"externalProjectId": &sub.ExternalID, "name": &sub.Name, "status": &sub.Status} {
		value, ok := text(fields, key)
		if fields == nil || !ok {
			return Subproject{}, rudy.InvalidResponse
		}
		*field = value
	}
	switch {
	case sub.ParentID != c.config.ParentProjectID:
		return Subproject{}, rudy.EndpointDenied
	case sub.ExternalID != c.config.ExternalProjectID, !segment(sub.ID), sub.ID == sub.ParentID:
		// 識別碼與母專案相同時，後續操作會落在母專案。
		return Subproject{}, rudy.InvalidResponse
	}
	return sub, 0
}

func (r SubprojectRequest) valid() bool {
	if strings.TrimSpace(r.Name) == "" || len(r.Name) > 256 || !utf8.ValidString(r.Name) ||
		r.IdempotencyKey == "" || len(r.IdempotencyKey) > 255 {
		return false
	}
	return !strings.ContainsFunc(r.IdempotencyKey, func(c rune) bool { return c <= ' ' || c > '~' })
}

func (c *Client) ensure(ctx context.Context, req SubprojectRequest) (Subproject, error) {
	if c.config.ProjectID != "" || !req.valid() {
		return Subproject{}, failure(rudy.InvalidRequest, "")
	}
	sub, found, err := c.find(ctx)
	if err != nil {
		return Subproject{}, err
	}
	if found {
		return usable(sub)
	}
	sub, ex, err := c.create(ctx, req)
	if err == nil {
		return usable(sub)
	}
	if ex == nil || ex.status == 0 && !ex.sent {
		return Subproject{}, err
	}
	conflict := ex.status == http.StatusConflict
	if ex.rejected() && !conflict {
		return Subproject{}, err
	}
	// 重新導向不會有可查回的結果，呼叫端已停止等待時也不再連線。
	if !ex.redirected() && ctx.Err() == nil {
		// 只查找一次，錯誤不取代建立請求的原因。
		if sub, found, _ := c.find(ctx); found {
			return usable(sub)
		}
	}
	if !conflict {
		err = errors.Join(err, &rudy.Error{Kind: rudy.UnknownOutcome, Reason: "creation unconfirmed"})
	}
	return Subproject{}, err
}

// usable 回報已封存的子專案，其外部識別碼不能再用。
func usable(sub Subproject) (Subproject, error) {
	if sub.Status == statusArchived {
		return sub, failure(rudy.InvalidRequest, CodeSubprojectArchived)
	}
	return sub, nil
}

// create 送出一次建立請求並核對回覆。
func (c *Client) create(ctx context.Context, req SubprojectRequest) (Subproject, *exchange, error) {
	var reply sdk.Object
	ex, err := c.call(ctx, retry.CreateProject, func(ctx context.Context) (err error) {
		reply, err = c.api.CreateSubproject(ctx, c.config.ParentProjectID, c.config.ExternalProjectID, req.Name, req.IdempotencyKey)
		return err
	})
	switch {
	case err != nil && ex != nil && ex.redirected():
		return Subproject{}, ex, failure(rudy.EndpointDenied, "")
	case err != nil:
		return Subproject{}, ex, err
	case ex.status != http.StatusCreated && ex.status != http.StatusOK:
		return Subproject{}, ex, ex.fail(rudy.InvalidResponse)
	}
	sub, kind := c.verify(reply)
	if kind != 0 {
		return Subproject{}, ex, ex.fail(kind)
	}
	return sub, ex, nil
}

// redirected 包含傳輸層拒絕的重新導向，該情況只留下連線後的 EndpointDenied。
func (ex *exchange) redirected() bool {
	return ex.status/100 == 3 || ex.sent && errors.Is(ex.err, rudy.EndpointDenied)
}

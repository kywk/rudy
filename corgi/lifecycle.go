package corgi

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	sdk "github.com/kywk/corgi/sdks/go"
	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/a2a"
	"github.com/kywk/rudy/internal/retry"
)

// 等待期間的查件間隔由 minPoll 起倍增。
const (
	minPoll = 250 * time.Millisecond
	maxPoll = 10 * time.Second
)

// agentBase 是單一發布別名在 Gateway 上的位址，名片與介面都在其下。
func agentBase(gateway, project, alias string) string {
	return strings.TrimRight(gateway, "/") + "/v1/projects/" + url.PathEscape(project) + "/agents/" + url.PathEscape(alias)
}

const interfacePath = "/http/v1"

// published 由已核對的目標組成 SDK 所需的資料，不必查詢目錄。
func published(target rudy.Target) sdk.Agent {
	return sdk.Agent{Alias: target.Alias, CardURL: agentBase(target.Gateway, target.ProjectID, target.Alias) + cardPath}
}

// check 在取得憑證與連線前核對紀錄屬於目前來源與 Gateway。專案與別名以紀錄為準。
func (c *Client) check(record rudy.TaskRecord) error {
	target := record.Target
	switch {
	case record.SourceID != c.source.ID:
		return refused(rudy.InvalidRequest, "record belongs to another source")
	case target.Kind != rudy.SourceCorgi || target.Protocol != rudy.A2AHTTPJSON ||
		strings.TrimRight(target.Gateway, "/") != strings.TrimRight(c.source.Endpoint, "/") ||
		!segment(target.ProjectID) || !segment(target.Alias) ||
		target.Endpoint != agentBase(target.Gateway, target.ProjectID, target.Alias)+interfacePath:
		return refused(rudy.EndpointDenied, "record targets another endpoint")
	}
	return nil
}

func (c *Client) checkTask(record rudy.TaskRecord) error {
	if record.SourceID == c.source.ID && record.TaskID == "" {
		return refused(rudy.InvalidRequest, "record has no task ID")
	}
	if err := c.check(record); err != nil {
		return err
	}
	if !segment(record.TaskID) {
		return refused(rudy.EndpointDenied, "task ID is not a path segment")
	}
	return nil
}

// begin 核對紀錄後取得本次操作的憑證。
func (c *Client) begin(ctx context.Context, record rudy.TaskRecord) (context.Context, error) {
	if err := c.checkTask(record); err != nil {
		return nil, err
	}
	return c.authorize(ctx)
}

// keep 回傳紀錄中已確認的狀態與識別碼。
func keep(record rudy.TaskRecord) rudy.Result {
	result := a2a.NewResult(record.Status)
	result.TaskID, result.Task = record.TaskID, &record
	return result
}

// adopt 採用該任務的回覆並更新紀錄。狀態無法辨識時保留紀錄原值。
func adopt(record rudy.TaskRecord, result rudy.Result) (rudy.Result, output) {
	if _, known := a2a.State(result); known {
		record.Status = result.Status
	}
	result.Status, result.Task = record.Status, &record
	return present(result)
}

// needsAction 說明停在需要輸入或授權的任務，繼續等待不會有進展。
func needsAction(result rudy.Result) error {
	state, _ := a2a.State(result)
	if !a2a.NeedsAction(state) {
		return nil
	}
	return &rudy.Error{Kind: rudy.UnsupportedCapability, SourceCode: state, Reason: "task requires caller action"}
}

// query 查件一次並更新停止證據，不驗證回條。
func (c *Client) query(ctx context.Context, record rudy.TaskRecord) (rudy.Result, output, error) {
	// 送件回覆與查回的識別碼也須核對，才能放入路徑。
	if err := c.checkTask(record); err != nil {
		return keep(record), output{}, err
	}
	var raw json.RawMessage
	ex, err := c.call(ctx, retry.Query, func(ctx context.Context) (err error) {
		raw, err = c.api.GetTaskRaw(ctx, published(record.Target), record.TaskID)
		return err
	})
	if err != nil {
		return keep(record), output{}, err
	}
	reply, ok := a2a.DecodeTask(raw)
	if reply.TaskID != record.TaskID {
		return keep(record), output{}, ex.fail(rudy.InvalidResponse)
	}
	result, out := adopt(record, reply)
	if !ok {
		return result, out, ex.fail(rudy.InvalidResponse)
	}
	confirm(result.Task, result.Metadata)
	return result, out, nil
}

// inspectTask 供只需要狀態與停止證據的操作使用。
func (c *Client) inspectTask(ctx context.Context, record rudy.TaskRecord) (rudy.TaskRecord, error) {
	live, err := c.begin(ctx, record)
	if err != nil {
		return record, err
	}
	result, _, err := c.query(live, record)
	return *result.Task, err
}

func (c *Client) get(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	live, err := c.begin(ctx, record)
	if err != nil {
		return keep(record), err
	}
	return c.fetch(live, record)
}

// fetch 查件一次並驗證回條。
func (c *Client) fetch(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	result, out, err := c.query(ctx, record)
	if err != nil {
		return result, err
	}
	return c.verifyReceipt(ctx, result, out), nil
}

func (c *Client) wait(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	ctx, cancel := c.policy.WaitContext(ctx)
	defer cancel()
	result := keep(record)
	for delay := minPoll; ; delay = min(2*delay, maxPoll) {
		// 每次查件重新取得憑證，等待期間輪替才會生效。
		live, err := c.begin(ctx, *result.Task)
		if err != nil {
			return result, err
		}
		if result, err = c.fetch(live, *result.Task); err != nil || result.Status != rudy.StatusAccepted {
			return result, err
		}
		if err := needsAction(result); err != nil {
			return result, err
		}
		if err := retry.Wait(ctx, delay); err != nil {
			return result, err
		}
	}
}

func (c *Client) cancel(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	ctx, err := c.begin(ctx, record)
	if err != nil {
		return keep(record), err
	}
	var raw json.RawMessage
	ex, err := c.call(ctx, retry.CancelTask, func(ctx context.Context) (err error) {
		raw, err = c.api.CancelTaskRaw(ctx, published(record.Target), record.TaskID)
		return err
	})
	status := ex.delivery()
	if err == nil {
		reply, ok := a2a.DecodeTask(raw)
		if !ok {
			err = ex.fail(rudy.InvalidResponse)
		}
		if reply.TaskID == record.TaskID {
			record.Stop.CancelAccepted = new(true)
			result, _ := adopt(record, reply)
			if result.Status == rudy.StatusCompleted {
				return c.finish(ctx, result)
			}
			return result, err
		}
		err = ex.fail(rudy.InvalidResponse)
	}
	switch status {
	case rudy.StatusRejected:
		// 先前已受理是確認過的事實，再次取消被拒不改寫。
		if record.Stop.CancelAccepted == nil {
			record.Stop.CancelAccepted = new(false)
		}
	case rudy.StatusUnknown:
		// 不明的是取消結果。以空白紀錄補上 UnknownOutcome，不影響任務狀態。
		_, err = retry.LostResponse(rudy.TaskRecord{}, err)
	}
	return keep(record), err
}

func (c *Client) recover(ctx context.Context, record rudy.TaskRecord) (rudy.Result, error) {
	if record.TaskID != "" || record.MessageID == "" {
		return c.get(ctx, record)
	}
	if err := c.check(record); err != nil {
		return keep(record), err
	}
	if !utf8.ValidString(record.MessageID) || strings.ContainsRune(record.MessageID, 0) {
		return keep(record), refused(rudy.InvalidRequest, "message ID is invalid")
	}
	record.Status = rudy.StatusUnknown
	ctx, err := c.authorize(ctx)
	if err == nil {
		record.TaskID, err = c.lookup(ctx, record)
	}
	if err != nil {
		_, err = retry.LostResponse(record, err)
		return keep(record), err
	}
	record.Status = rudy.StatusAccepted
	return c.fetch(ctx, record)
}

// lookup 依訊息識別碼查回任務識別碼。
func (c *Client) lookup(ctx context.Context, record rudy.TaskRecord) (string, error) {
	var task sdk.Object
	ex, err := c.call(ctx, retry.Query, func(ctx context.Context) (err error) {
		task, err = c.api.RecoverTask(ctx, published(record.Target), record.MessageID)
		return err
	})
	if err != nil {
		return "", err
	}
	// 只採用識別碼，其他欄位由之後的查件核對。
	var page struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if !a2a.Distinct(ex.body) || json.Unmarshal(ex.body, &page) != nil || slices.ContainsFunc(page.Tasks, func(raw json.RawMessage) bool { return !a2a.Distinct(raw) }) {
		return "", ex.fail(rudy.InvalidResponse)
	}
	id, _ := task["id"].(string)
	if id == "" {
		return "", failure(rudy.UnknownOutcome, CodeMessageNotFound)
	}
	return id, nil
}

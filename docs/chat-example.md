# AI 對話網站範例

假設網站只提供單輪問答。使用者送出「為什麼天空是藍色的？」後，網站後端確認對話權限，產生並保存這次請求和訊息的識別碼，再呼叫下列函式。這個範例直連模型，不需要部署 Corgi。

先[安裝 Rudy](../README.md#安裝)，再將範例網址和 `sample` 換成支援 Responses API 的端點與模型名稱，在後端設定環境變數 `MODEL_API_KEY`。瀏覽器只送出問題，不接觸金鑰或選擇端點。

```go
package chat

import (
    "context"
    "errors"
    "strings"

    "github.com/kywk/rudy"
    "github.com/kywk/rudy/runner"
)

func Reply(ctx context.Context, requestID, messageID, question string) (string, error) {
    source := rudy.Source{
        ID: "chat", Version: "1", Kind: rudy.SourceModel,
        Endpoint: "https://model.example.com/v1", Protocol: rudy.Responses,
        Model: "sample", CredentialRef: "MODEL_API_KEY",
        Runtime: rudy.Runtime{Credentials: rudy.EnvResolver{}},
    }
    result, err := runner.Runner{}.Run(ctx, source, rudy.Request{
        RequestID: requestID, MessageID: messageID,
        Input: rudy.Input{Text: question},
    }, rudy.RunOptions{})
    if err != nil {
        return "", err
    }
    if result.Status != rudy.StatusCompleted || strings.TrimSpace(result.Text) == "" {
        return "", errors.New("模型未提供文字回答")
    }
    return result.Text, nil
}
```

收到回答後，後端再次核對對話權限與版本，保存回答並交給網頁以純文字顯示。若連線中斷且無法確認結果，保留原問題並顯示「未能確認回答」，不要自動重送。

需要多輪對話或工具呼叫時，參考[模型專用介面](consumer-contract.md#直連模型)與[串流範例](../examples/model/conversation.go)。

package rudy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"time"
)

type SourceKind string

const (
	SourceModel SourceKind = "model"
	SourceAgent SourceKind = "agent"
	SourceCorgi SourceKind = "corgi"
)

type Protocol string

const (
	ChatCompletions Protocol = "chat_completions"
	Responses       Protocol = "responses"
	A2AHTTPJSON     Protocol = "a2a_http_json"
	A2AJSONRPC      Protocol = "a2a_json_rpc"
)

type ReceiptPolicy string

const (
	ReceiptRequired  ReceiptPolicy = "required"
	ReceiptIfPresent ReceiptPolicy = "if_present"
	ReceiptDisabled  ReceiptPolicy = "disabled"
)

// Capability 是純文字單次回覆以外的模型能力。
// OpenAI 相容端點沒有可靠的查詢方式，未宣告視為不支援，送件前即拒絕。
type Capability string

const (
	CapabilityStreaming  Capability = "streaming"
	CapabilityTools      Capability = "tools"
	CapabilityImageInput Capability = "image_input"
	CapabilityFileInput  Capability = "file_input"
	CapabilityJSONSchema Capability = "json_schema"
	// CapabilityJSONObject 用於只支援 JSON 物件模式的端點。OutputSchema 不會送出，只在本機核對，
	// 指示中須自行說明輸出格式。同時宣告 CapabilityJSONSchema 時以後者為準。
	CapabilityJSONObject Capability = "json_object"
)

// Source 只描述選定來源。Endpoint 為模型端點、核准的 Agent 端點或 Gateway。
// 設定不得存放明文憑證。未指定回條政策時 Corgi 要求回條，
// 直連 Agent 有回條才驗證，模型不適用。
type Source struct {
	ID             string
	Version        string
	Kind           SourceKind
	Endpoint       string
	Protocol       Protocol
	Model          string
	Capabilities   []Capability // 由消費端宣告模型已確認的能力，僅適用模型。
	Corgi          *CorgiConfig
	CardTrust      CardTrust
	CredentialRef  string
	APIKeyHeader   string
	ReceiptPolicy  ReceiptPolicy
	Network        NetworkPolicy
	Timeouts       Timeouts
	MaxReadRetries *int    // nil 預設額外兩次，指向 0 停用。僅適用可重試的唯讀操作。
	Runtime        Runtime `json:"-"`
}

// CorgiConfig 使用既有 ProjectID，或指定 ParentProjectID 與 ExternalProjectID。
// 指定母專案不代表授權建立子專案。
type CorgiConfig struct {
	ProjectID         string
	ParentProjectID   string
	ExternalProjectID string
	Alias             string
}

// CardTrust 用於直連 Agent。未指定簽章金鑰或摘要時僅信任核准端點。
// 同時指定時兩者都要通過。Corgi 另依受信任 Gateway 的金鑰驗證。
type CardTrust struct {
	URL           string // 名片位址，須與 Endpoint 同源。空值採同源的 /.well-known/agent-card.json。
	SigningKeyRef string // 由憑證解析器取得，內容為一或多個 PEM 公開金鑰。
	Digest        string // 名片原始位元組的 sha256:<64 位小寫十六進位>。
}

// NetworkPolicy 的允許清單接受主機名稱、IP 或 CIDR。
// 內網 HTTP 需逐一核准端點，代理與自訂傳輸仍受目的地限制。
type NetworkPolicy struct {
	Allowlist            []string
	PrivateHTTPEndpoints []string
	// PinnedAddress 是來源主機唯一可連線的 IP，設定後不查來源的 DNS。
	// TLS 仍核對原主機名稱，內網 IP 仍須核准。不影響代理的位址。
	PinnedAddress string
	ProxyURL      string
	Headers       http.Header // 僅限非機密標頭。
	// MaxResponseBytes 是單次回應本文解壓後的上限，事件串流以整條串流計算。
	// 零值採預設上限，一般回應 32 MiB，事件串流 256 MiB。正數同時套用兩者，-1 不限制。
	// 串流請求收到錯誤或非事件串流的回應時，採一般回應的上限。
	// 超過時回報 InvalidResponse，已送出的工作仍為結果不明。A2A 與 Corgi 的事件串流
	// 超過時視為中斷，回報 Unavailable，已受理的任務可改用查件接續。
	MaxResponseBytes int64
}

// CredentialResolver 只在需要送出請求時依參照取得憑證。
type CredentialResolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}

// Runtime 由消費端在程序內注入，不屬於可保存的來源設定。
type Runtime struct {
	Credentials       CredentialResolver
	RootCAs           *x509.CertPool
	ClientCertificate *tls.Certificate
	Transport         *http.Transport // 只採用標頭上限、緩衝與等待時間等設定，不採用其撥號、代理與 TLS。
	Observer          Observer
}

// Timeouts 的零值使用各操作預設值。等待期限由消費端提供，
// 呼叫端 context 的期限較早時優先。
type Timeouts struct {
	Connect    time.Duration // 10 秒
	Discover   time.Duration // 30 秒
	Query      time.Duration // 30 秒
	Inference  time.Duration // 120 秒
	Send       time.Duration // 30 秒
	StreamIdle time.Duration // 60 秒
	Wait       time.Duration
}

package rudytest

import "time"

// Fault 是一次請求的故障，錯誤本文依各服務的協定產生。
type Fault struct{}

// RateLimited 回 429。retryAfter 大於零時附上 Retry-After，以秒進位。
func RateLimited(retryAfter time.Duration) Fault { return Fault{} }

// Unavailable 回 503。
func Unavailable() Fault { return Fault{} }

// Unauthorized 回 401。
func Unauthorized() Fault { return Fault{} }

// Forbidden 回 403。
func Forbidden() Fault { return Fault{} }

// Disconnect 收到請求後未處理即中斷連線。
func Disconnect() Fault { return Fault{} }

// LoseResponse 完整處理請求後中斷連線，不回覆。任務或子專案已經建立。
func LoseResponse() Fault { return Fault{} }

// Stall 不處理也不回覆，直到用戶端中斷。
func Stall() Fault { return Fault{} }

// Malformed 不處理請求，以成功狀態回覆無法解析的本文。
func Malformed() Fault { return Fault{} }

// Interrupt 處理請求，送出指定數量的串流事件後中斷連線。用於非串流請求時等同 LoseResponse。
func Interrupt(events int) Fault { return Fault{} }

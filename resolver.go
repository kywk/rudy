package rudy

import (
	"context"
	"os"
	"strings"
)

// EnvResolver 以參照作為環境變數名稱，每次請求重新讀取。
type EnvResolver struct{}

func (EnvResolver) Resolve(ctx context.Context, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return credential(os.Getenv(ref))
}

// MemoryResolver 以參照查表。共用期間不得修改此表。
type MemoryResolver map[string]string

func (m MemoryResolver) Resolve(ctx context.Context, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return credential(m[ref])
}

func credential(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", AuthenticationFailed
	}
	return value, nil
}

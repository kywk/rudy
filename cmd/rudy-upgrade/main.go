// rudy-upgrade 供維護人員盤點使用 Rudy 的專案，並準備逐案升級的修補檔與報告。
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/kywk/rudy/internal/upgrade"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	code := upgrade.Main(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

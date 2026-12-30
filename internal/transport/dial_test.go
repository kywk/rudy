package transport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

// 雙堆疊主機的第一個位址不通時改用下一個，只在建立連線階段嘗試。
func TestDialAny(t *testing.T) {
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := dead.Addr().String()
	dead.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := dialAny(ctx, []string{refused, live.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	if got := conn.RemoteAddr().String(); got != live.Addr().String() {
		t.Errorf("連至 %s", got)
	}
	conn.Close()
	if conn, err := dialAny(ctx, []string{refused, refused}); err == nil || conn != nil {
		t.Error("全部拒絕時應回報錯誤")
	}
	cancel()
	if _, err := dialAny(ctx, []string{refused, live.Addr().String()}); !errors.Is(err, context.Canceled) {
		t.Errorf("取消後應回報取消：%v", err)
	}
}

// 任何一個位址未核准就全部拒絕，不可略過後改用其他位址。
func TestPinnedKeepsOrderAndRejectsMixed(t *testing.T) {
	u := &url.URL{Scheme: "https", Host: "agent.invalid"}
	public := []netip.Addr{netip.MustParseAddr("2606:4700::1111"), netip.MustParseAddr("8.8.8.8")}
	got, err := pinned(u, public, nil)
	if want := []string{"[2606:4700::1111]:443", "8.8.8.8:443"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	if got, err := pinned(u, append(public, netip.MustParseAddr("10.0.0.1")), nil); !errors.Is(err, rudy.EndpointDenied) || got != nil {
		t.Errorf("%v, %v", got, err)
	}
}

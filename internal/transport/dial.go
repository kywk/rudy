package transport

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/transport/policy"
)

// 同一次解析核對所有答案，直連與 CONNECT 都只使用數字位址。
func resolve(ctx context.Context, u *url.URL, allow []string) ([]string, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return nil, err
	}
	return pinned(u, ips, allow)
}

// pinned 依解析順序回傳可連線的位址。任何一個未核准即全部拒絕。
func pinned(u *url.URL, ips []netip.Addr, allow []string) ([]string, error) {
	if len(ips) == 0 {
		return nil, rudy.Unavailable
	}
	for _, ip := range ips {
		if !policy.Address(u, ip, allow) {
			return nil, rudy.EndpointDenied
		}
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	addresses := make([]string, len(ips))
	for i, ip := range ips {
		addresses[i] = net.JoinHostPort(ip.Unmap().String(), port)
	}
	return addresses, nil
}

// dialAny 依序嘗試建立 TCP 連線，此時尚未送出任何內容。
// 剩餘時間平分給尚未嘗試的位址，單一位址沒有回應時不會用完整個連線期限。
func dialAny(ctx context.Context, addresses []string) (conn net.Conn, err error) {
	deadline, bounded := ctx.Deadline()
	for i, address := range addresses {
		attempt, cancel := ctx, context.CancelFunc(func() {})
		if left := len(addresses) - i; bounded && left > 1 {
			attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(left))
		}
		conn, err = new(net.Dialer).DialContext(attempt, "tcp", address)
		cancel()
		if err == nil || ctx.Err() != nil {
			break
		}
	}
	return conn, err
}

func (c *client) dial(ctx context.Context, target, proxy []string) (net.Conn, error) {
	if len(proxy) == 0 {
		return dialAny(ctx, target)
	}
	conn, err := dialAny(ctx, proxy)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	tunnel, err := c.connect(ctx, conn, target[0])
	if !stop() || err != nil {
		conn.Close()
		if err == nil {
			err = ctx.Err()
		}
		return nil, err
	}
	return tunnel, nil
}

// 代理 TLS 與來源 TLS 分開，代理永遠不取得來源的用戶端憑證或標頭。
func (c *client) connect(ctx context.Context, conn net.Conn, target string) (net.Conn, error) {
	if c.proxy.Scheme == "https" {
		secure := tls.Client(conn, &tls.Config{ServerName: c.proxy.Hostname(), RootCAs: c.base.TLSClientConfig.RootCAs, MinVersion: tls.VersionTLS12})
		if err := secure.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		conn = secure
	}
	req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target}
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(io.LimitReader(conn, 64<<10))
	resp, err := http.ReadResponse(reader, req)
	if err != nil || resp.StatusCode != http.StatusOK || reader.Buffered() != 0 {
		return nil, rudy.Unavailable
	}
	return conn, nil
}

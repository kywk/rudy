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

	"github.com/kywk/rudy"
	"github.com/kywk/rudy/internal/transport/policy"
)

// 同一次解析核對所有答案，直連與 CONNECT 都只使用數字位址。
func resolve(ctx context.Context, u *url.URL, allow []string) (string, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return "", err
	}
	return pinned(u, ips, allow)
}

func pinned(u *url.URL, ips []netip.Addr, allow []string) (string, error) {
	if len(ips) == 0 {
		return "", rudy.Unavailable
	}
	for _, ip := range ips {
		if !policy.Address(u, ip, allow) {
			return "", rudy.EndpointDenied
		}
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return net.JoinHostPort(ips[0].Unmap().String(), port), nil
}

func (c *client) dial(ctx context.Context, target, proxy string) (net.Conn, error) {
	address := target
	if proxy != "" {
		address = proxy
	}
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", address)
	if err != nil || proxy == "" {
		return conn, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	tunnel, err := c.connect(ctx, conn, target)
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

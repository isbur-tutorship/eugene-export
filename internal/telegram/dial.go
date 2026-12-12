package telegram

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/gotd/td/telegram/dcs"
	"golang.org/x/net/proxy"

	"github.com/isbur-tutorship/eugene-export/internal/config"
)

const dialTimeout = 15 * time.Second

// Resolver builds the MTProto dialer. With the proxy disabled, gotd uses its
// built-in DC address list and a direct TCP dial. With SOCKS5, those same DC
// IPs are dialed through the proxy (golang.org/x/net/proxy), which is the
// pattern gotd documents for SOCKS.
func Resolver(p config.Proxy) (dcs.Resolver, error) {
	var base func(ctx context.Context, network, addr string) (net.Conn, error)
	if !p.Enabled {
		dialer := &net.Dialer{Timeout: dialTimeout}
		base = dialer.DialContext
	} else {
		var auth *proxy.Auth
		if p.Username != "" {
			auth = &proxy.Auth{User: p.Username, Password: p.Password}
		}
		addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
		dialer, err := proxy.SOCKS5("tcp", addr, auth, proxy.Direct)
		if err != nil {
			return nil, fmt.Errorf("socks5: %w", err)
		}
		ctxDialer, ok := dialer.(proxy.ContextDialer)
		if !ok {
			return nil, fmt.Errorf("socks5: dialer has no DialContext")
		}
		base = ctxDialer.DialContext
	}
	return dcs.Plain(dcs.PlainOptions{
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
			defer cancel()
			conn, err := base(dialCtx, network, addr)
			if err != nil {
				return nil, fmt.Errorf("mtproto dial: %w", err)
			}
			return conn, nil
		},
	}), nil
}

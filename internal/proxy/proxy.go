package proxy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"grass-go/internal/config"

	xproxy "golang.org/x/net/proxy"
)

type SOCKS5Dialer struct {
	addr   string
	auth   *xproxy.Auth
	dialer xproxy.Dialer
}

func NewSOCKS5Dialer(p config.ProxyInfo) (*SOCKS5Dialer, error) {
	addr := p.Address()
	auth := &xproxy.Auth{
		User:     p.Username,
		Password: p.Password,
	}
	d, err := xproxy.SOCKS5("tcp", addr, auth, xproxy.Direct)
	if err != nil {
		return nil, fmt.Errorf("failed to create SOCKS5 dialer for %s: %w", addr, err)
	}
	return &SOCKS5Dialer{
		addr:   addr,
		auth:   auth,
		dialer: d,
	}, nil
}

func (d *SOCKS5Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if cd, ok := d.dialer.(xproxy.ContextDialer); ok {
		return cd.DialContext(ctx, network, addr)
	}
	return d.dialer.Dial(network, addr)
}

func (d *SOCKS5Dialer) HTTPTransport() *http.Transport {
	return &http.Transport{
		DialContext:           d.DialContext,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:  10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

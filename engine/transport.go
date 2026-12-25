package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

// TransportConfig controls network, TLS, proxy, and socket tuning.
type TransportConfig struct {
	ConnectTimeout   time.Duration
	Timeout          time.Duration
	DisableIPv6      bool
	Interface        string
	CheckCertificate bool
	CACertPath       string
	ClientCertPath   string
	ClientKeyPath    string
	AllProxy         string
	AllProxyUser     string
	AllProxyPasswd   string
	HTTPProxy        string
	HTTPProxyUser    string
	HTTPProxyPasswd  string
	HTTPSProxy       string
	HTTPSProxyUser   string
	HTTPSProxyPasswd string
	NoProxy          string
	MinTLSVersion    string
	DisableKeepAlive bool
	ForceHTTP1       bool
	MaxConnsPerHost      int
	RecvBufSize          int
	DSCP                 int
	MultipleInterface    string
	AsyncDNS             bool
	EnableAsyncDNS6      bool
	AsyncDNSServer       string
	ProxyMethod          string
	EnableHTTPPipelining bool
}

// BuildTransport constructs a tuned *http.Transport.
// When ForceHTTP1 is true, HTTP/2 is disabled so parallel range workers get independent TCP streams.
func BuildTransport(cfg TransportConfig) (*http.Transport, error) {
	connectTimeout := cfg.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = 30 * time.Second
	}
	// Leave recvBuf at 0 by default so Linux TCP receive-window autotuning (tcp_rmem) can scale up dynamically.
	recvBuf := cfg.RecvBufSize

	var resolver *net.Resolver
	dnsServers := splitCSV(cfg.AsyncDNSServer)
	if len(dnsServers) > 0 {
		var dnsIdx atomic.Uint64
		resolver = &net.Resolver{
			PreferGo: true,
			Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
				srv := dnsServers[int(dnsIdx.Add(1)-1)%len(dnsServers)]
				if !strings.Contains(srv, ":") {
					srv += ":53"
				}
				netType := "udp"
				if cfg.DisableIPv6 || !cfg.EnableAsyncDNS6 {
					netType = "udp4"
				}
				d := &net.Dialer{Timeout: connectTimeout}
				return d.DialContext(ctx, netType, srv)
			},
		}
	} else if cfg.AsyncDNS {
		resolver = &net.Resolver{PreferGo: true}
	}

	ifaces := splitCSV(cfg.MultipleInterface)
	if len(ifaces) == 0 && cfg.Interface != "" {
		ifaces = []string{cfg.Interface}
	}
	var ifaceIdx atomic.Uint64

	baseDialer := &net.Dialer{
		Timeout:   connectTimeout,
		KeepAlive: 30 * time.Second,
		Resolver:  resolver,
		Control:   socketControl(cfg.Interface, recvBuf, cfg.DSCP),
	}

	dialContext := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if cfg.DisableIPv6 {
			if network == "tcp" {
				network = "tcp4"
			}
		}
		if len(ifaces) > 1 {
			iface := ifaces[int(ifaceIdx.Add(1)-1)%len(ifaces)]
			d := &net.Dialer{
				Timeout:   connectTimeout,
				KeepAlive: 30 * time.Second,
				Resolver:  resolver,
				Control:   socketControl(iface, recvBuf, cfg.DSCP),
			}
			return d.DialContext(ctx, network, addr)
		}
		return baseDialer.DialContext(ctx, network, addr)
	}

	minTLS := uint16(tls.VersionTLS12)
	switch strings.ToLower(strings.TrimSpace(cfg.MinTLSVersion)) {
	case "tlsv1.3", "tls1.3", "1.3":
		minTLS = tls.VersionTLS13
	case "tlsv1.2", "tls1.2", "1.2", "":
		minTLS = tls.VersionTLS12
	case "tlsv1.1", "tls1.1", "1.1":
		minTLS = tls.VersionTLS11
	}

	tlsCfg := &tls.Config{
		InsecureSkipVerify: !cfg.CheckCertificate,
		ClientSessionCache: tls.NewLRUClientSessionCache(256),
		MinVersion:         minTLS,
	}
	if cfg.CACertPath != "" {
		pemData, err := os.ReadFile(ExpandPath(cfg.CACertPath))
		if err != nil {
			return nil, fmt.Errorf("read ca-certificate %s: %w", cfg.CACertPath, err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pemData) {
			return nil, fmt.Errorf("failed to parse CA cert %s", cfg.CACertPath)
		}
		tlsCfg.RootCAs = pool
	}
	if cfg.ClientCertPath != "" && cfg.ClientKeyPath != "" {
		cert, err := tls.LoadX509KeyPair(ExpandPath(cfg.ClientCertPath), ExpandPath(cfg.ClientKeyPath))
		if err != nil {
			return nil, fmt.Errorf("load client cert/key: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}

	proxyFunc := buildProxyFunc(cfg)
	maxConns := cfg.MaxConnsPerHost
	if maxConns <= 0 {
		maxConns = 128
	}

	tr := &http.Transport{
		Proxy:                 proxyFunc,
		DialContext:           dialContext,
		TLSClientConfig:       tlsCfg,
		ForceAttemptHTTP2:     !cfg.ForceHTTP1,
		DisableKeepAlives:     cfg.DisableKeepAlive,
		DisableCompression:    true, // we manage gzip explicitly for accurate byte ranges & Content-Length
		MaxIdleConns:          512,
		MaxIdleConnsPerHost:   maxConns,
		MaxConnsPerHost:       0, // controlled by engine scheduler
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: cfg.Timeout,
		ExpectContinueTimeout: 1 * time.Second,
		ReadBufferSize:        32 << 10, // 32 KiB: large body reads bypass bufio via 256 KiB ioBufPool
		WriteBufferSize:       4 << 10,
	}
	if cfg.ForceHTTP1 && !cfg.EnableHTTPPipelining {
		tr.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
	}
	return tr, nil
}

func buildProxyFunc(cfg TransportConfig) func(*http.Request) (*url.URL, error) {
	if cfg.AllProxy == "" && cfg.HTTPProxy == "" && cfg.HTTPSProxy == "" && cfg.NoProxy == "" {
		return http.ProxyFromEnvironment
	}
	noProxyList := splitCSV(cfg.NoProxy)
	return func(req *http.Request) (*url.URL, error) {
		host := req.URL.Hostname()
		for _, np := range noProxyList {
			if np == "*" || host == np || strings.HasSuffix(host, "."+np) {
				return nil, nil
			}
		}
		var raw, user, pass string
		switch req.URL.Scheme {
		case "https":
			raw, user, pass = cfg.HTTPSProxy, cfg.HTTPSProxyUser, cfg.HTTPSProxyPasswd
		case "http":
			raw, user, pass = cfg.HTTPProxy, cfg.HTTPProxyUser, cfg.HTTPProxyPasswd
		}
		if raw == "" {
			raw, user, pass = cfg.AllProxy, cfg.AllProxyUser, cfg.AllProxyPasswd
		}
		if raw == "" {
			return http.ProxyFromEnvironment(req)
		}
		if !strings.Contains(raw, "://") {
			raw = "http://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil {
			return nil, err
		}
		if u.User == nil && user != "" {
			u.User = url.UserPassword(user, pass)
		}
		return u, nil
	}
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

package client

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
)

// ErrOutboundBlocked is returned for requests stopped by BlockOutboundRequests.
var ErrOutboundBlocked = errors.New("outbound request blocked (BLOCK_OUTBOUND_REQUESTS=true)")

// BlockOutboundRequests makes every HTTP request the backend sends to a host
// other than localhost fail with ErrOutboundBlocked. Call it once at startup,
// before any request is sent.
//
// It covers http.DefaultTransport, which every client without its own
// transport uses (PoE, Discord, Twitch, poe.ninja), and the PoB client's own
// transport. Postgres and Kafka connections are not HTTP and are unaffected.
func BlockOutboundRequests() {
	http.DefaultTransport = loopbackOnly(http.DefaultTransport)
	httpClient.Transport = loopbackOnly(httpClient.Transport)
}

type loopbackOnlyTransport struct {
	next http.RoundTripper
}

func loopbackOnly(next http.RoundTripper) http.RoundTripper {
	return &loopbackOnlyTransport{next: next}
}

func (t *loopbackOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if isLoopbackHost(req.URL.Hostname()) {
		return t.next.RoundTrip(req)
	}
	// RoundTrip must close the request body, also when it fails.
	if req.Body != nil {
		_ = req.Body.Close()
	}
	// Only the host: paths and queries can carry user ids or tokens.
	slog.Warn("blocked outbound request", "method", req.Method, "host", req.URL.Host)
	return nil, fmt.Errorf("%w: %s", ErrOutboundBlocked, req.URL.Host)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

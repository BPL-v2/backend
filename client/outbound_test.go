package client

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingTransport struct{ calls int }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls++
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestLoopbackOnly_AllowsLoopbackHosts(t *testing.T) {
	for _, url := range []string{
		"http://localhost:8080/import",
		"http://LOCALHOST/x",
		"http://127.0.0.1:9000/x",
		"http://127.1.2.3/x",
		"http://[::1]:8000/x",
	} {
		next := &countingTransport{}
		req := httptest.NewRequest(http.MethodGet, url, nil)
		resp, err := loopbackOnly(next).RoundTrip(req)
		require.NoError(t, err, url)
		assert.Equal(t, http.StatusOK, resp.StatusCode, url)
		assert.Equal(t, 1, next.calls, url)
	}
}

func TestLoopbackOnly_BlocksEverythingElse(t *testing.T) {
	for _, url := range []string{
		"https://api.pathofexile.com/character/poe2",
		"https://discord.com/api/users/@me",
		"https://api.twitch.tv/helix/streams",
		"http://10.0.0.5/x",
		"http://192.168.1.10:8080/x",
		"http://localhost.evil.example/x",
		"http://host.docker.internal:8000/x",
	} {
		next := &countingTransport{}
		req := httptest.NewRequest(http.MethodGet, url, nil)
		resp, err := loopbackOnly(next).RoundTrip(req)
		assert.Nil(t, resp, url)
		assert.True(t, errors.Is(err, ErrOutboundBlocked), url)
		assert.Equal(t, 0, next.calls, url)
	}
}

type closeTracker struct {
	io.Reader
	closed bool
}

func (c *closeTracker) Close() error { c.closed = true; return nil }

func TestLoopbackOnly_ClosesBodyOfBlockedRequest(t *testing.T) {
	body := &closeTracker{Reader: strings.NewReader("{}")}
	req := httptest.NewRequest(http.MethodPost, "https://api.pathofexile.com/x", body)
	_, err := loopbackOnly(&countingTransport{}).RoundTrip(req)
	require.Error(t, err)
	assert.True(t, body.closed)
}

func TestLoopbackOnly_ThroughHTTPClient(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	c := &http.Client{Transport: loopbackOnly(http.DefaultTransport)}

	resp, err := c.Get(server.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)

	_, err = c.Get("https://api.pathofexile.com/")
	assert.True(t, errors.Is(err, ErrOutboundBlocked))
}

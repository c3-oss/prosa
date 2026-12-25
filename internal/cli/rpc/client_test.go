package rpc

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A server that reads a large file before it answers takes longer than any other call.
func TestWaitingForAnAnswer(t *testing.T) {
	limit := func(c *http.Client) time.Duration {
		return c.Transport.(*bearerTransport).base.(*http.Transport).ResponseHeaderTimeout
	}
	require.Equal(t, time.Minute, limit(httpClient("")))
	require.Equal(t, time.Hour, limit(waitingClient("", time.Hour)))
}

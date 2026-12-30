package handlers

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBeginAdmissionByPeer(t *testing.T) {
	h := NewAuthHandler(nil)
	now := time.Now()
	for range beginsPerMinute {
		require.True(t, h.allowBegin("192.0.2.1:5000", now))
	}
	require.False(t, h.allowBegin("192.0.2.1:5001", now))
	require.True(t, h.allowBegin("192.0.2.2:5001", now))
	for range beginsPerMinute + 1 {
		require.True(t, h.allowBegin("127.0.0.1:5000", now), "clients behind a proxy do not share an allowance")
		require.True(t, h.allowBegin("172.18.0.1:5000", now))
		require.True(t, h.allowBegin("[::1]:5000", now))
	}
	require.True(t, h.allowBegin("192.0.2.1:5001", now.Add(time.Minute)))
}

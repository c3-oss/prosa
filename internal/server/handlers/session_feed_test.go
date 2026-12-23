package handlers

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSlowStreamDoesNotHoldBackTheOthers(t *testing.T) {
	slow, quick := make(chan string, 1), make(chan string, 2)
	stopped := false
	run := &feedRun{cancel: func() { stopped = true }, subs: map[chan string]struct{}{slow: {}, quick: {}}}
	f := &sessionFeed{run: run}

	f.publish(run, "a")
	f.publish(run, "b")
	require.Equal(t, "a", <-slow)
	_, open := <-slow
	require.False(t, open, "the slow stream ends")
	require.Equal(t, "a", <-quick)
	require.Equal(t, "b", <-quick)
	require.False(t, stopped)

	f.drop(run, slow)
	f.drop(run, quick)
	require.True(t, stopped, "the last stream ends the connection")
	require.Nil(t, f.run)
}

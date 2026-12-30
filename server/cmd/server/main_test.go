package main

import (
	"errors"
	"net/http"
	"os"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

type lifecycleStub struct {
	listener, workers chan error
}

func (s *lifecycleStub) Start() error { return <-s.listener }
func (s *lifecycleStub) Stop() error {
	close(s.listener)
	return <-s.workers
}

func TestHeadlessWaitsForWorkersAfterListenerCloses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &lifecycleStub{make(chan error, 1), make(chan error)}
		signals := make(chan os.Signal, 1)
		result := make(chan error, 1)
		go func() { result <- serveHeadless(s, signals) }()
		signals <- os.Interrupt
		synctest.Wait()
		require.Empty(t, result, "listener closed while workers still draining")
		err := errors.New("drain timed out")
		s.workers <- err
		require.ErrorIs(t, <-result, err)
	})
}

func TestHeadlessCleansUpOnListenFailure(t *testing.T) {
	for _, err := range []error{http.ErrServerClosed, errors.New("address in use")} {
		s := &lifecycleStub{make(chan error, 1), make(chan error, 1)}
		s.listener <- err
		s.workers <- nil
		got := serveHeadless(s, nil)
		require.Empty(t, s.workers)
		if err == http.ErrServerClosed {
			require.NoError(t, got)
		} else {
			require.ErrorIs(t, got, err)
		}
	}
}

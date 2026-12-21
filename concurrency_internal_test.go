package bender

import (
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func blockedWaiters(c *Container) int {
	c.runtime.ops.waits.mu.Lock()
	defer c.runtime.ops.waits.mu.Unlock()
	n := 0
	for _, e := range c.runtime.ops.waits.edges {
		n += len(e)
	}
	return n
}

func waitForBlockedWaiters(t *testing.T, c *Container, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for blockedWaiters(c) < n {
		if time.Now().After(deadline) {
			t.Fatalf("expected %d blocked waiters, got %d", n, blockedWaiters(c))
		}
		runtime.Gosched()
	}
}

func recvErr(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: waiter never released")
		return nil
	}
}

type panicky struct{}

func panickyContainer(calls *atomic.Int64, entered chan<- struct{}, release <-chan struct{}) *Container {
	return New(ModuleFunc(func(b *Binder) {
		Provide[*panicky](b).In(SingletonScope()).Register(func() *panicky {
			if calls.Add(1) == 1 {
				entered <- struct{}{}
				<-release
				panic("boom")
			}
			return &panicky{}
		})
	}))
}

func TestSingletonPanicReleasesWaiters(t *testing.T) {
	var calls atomic.Int64
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	c := panickyContainer(&calls, entered, release)

	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		_, _ = Resolve[*panicky](c)
	}()
	<-entered

	waiter := make(chan error, 1)
	go func() {
		_, err := Resolve[*panicky](c)
		waiter <- err
	}()
	waitForBlockedWaiters(t, c, 1)
	close(release)

	assert.Equal(t, "boom", <-panicked)
	err := recvErr(t, waiter)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrProviderPanicked))
	assert.Equal(t, 0, blockedWaiters(c))
}

func TestSingletonPanicAllowsRetry(t *testing.T) {
	var calls atomic.Int64
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	close(release)
	c := panickyContainer(&calls, entered, release)

	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		_, _ = Resolve[*panicky](c)
	}()
	assert.Equal(t, "boom", <-done)

	retry := make(chan error, 1)
	var v *panicky
	go func() {
		var err error
		v, err = Resolve[*panicky](c)
		retry <- err
	}()
	require.NoError(t, recvErr(t, retry))
	assert.NotNil(t, v)
	assert.Equal(t, int64(2), calls.Load())
}

type flaky struct{}

func TestSingletonProviderErrorAllowsRetry(t *testing.T) {
	var calls atomic.Int64
	c := New(ModuleFunc(func(b *Binder) {
		Provide[*flaky](b).In(SingletonScope()).Register(func() (*flaky, error) {
			if calls.Add(1) == 1 {
				return nil, errors.New("transient failure")
			}
			return &flaky{}, nil
		})
	}))

	_, err := Resolve[*flaky](c)
	require.Error(t, err)

	v1, err := Resolve[*flaky](c)
	require.NoError(t, err)
	v2, err := Resolve[*flaky](c)
	require.NoError(t, err)
	assert.Same(t, v1, v2)
	assert.Equal(t, int64(2), calls.Load())
}

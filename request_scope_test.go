package bender_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type reqScopedResource struct {
	ID int64
}

func TestRequestScopeConstructedOnce(t *testing.T) {
	var created atomic.Int64
	gate := make(chan struct{})
	var entered atomic.Int64

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*reqScopedResource](b).In(bender.RequestScope()).Register(func() *reqScopedResource {
			if entered.Add(1) == 1 {
				<-gate
			}
			return &reqScopedResource{ID: created.Add(1)}
		})
	}))

	scope := root.CreateScope()
	const workers = 16
	results := make([]*reqScopedResource, workers)
	errs := make(chan error, workers)
	var start sync.WaitGroup
	start.Add(workers)

	for i := 0; i < workers; i++ {
		i := i
		go func() {
			start.Done()
			start.Wait()
			v, err := bender.Resolve[*reqScopedResource](scope)
			results[i] = v
			errs <- err
		}()
	}

	close(gate)
	for _, err := range awaitAll(t, workers, errs) {
		require.NoError(t, err)
	}

	assert.Equal(t, int64(1), created.Load())
	assert.Equal(t, int64(1), entered.Load())
	for i := 1; i < workers; i++ {
		assert.Same(t, results[0], results[i])
	}
}

func TestRequestScopeConcurrentWaiters(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int64

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*reqScopedResource](b).In(bender.RequestScope()).Register(func() *reqScopedResource {
			if calls.Add(1) == 1 {
				entered <- struct{}{}
				<-release
			}
			return &reqScopedResource{ID: 1}
		})
	}))

	scope := root.CreateScope()
	errs := make(chan error, 4)
	var first *reqScopedResource
	go func() {
		var err error
		first, err = bender.Resolve[*reqScopedResource](scope)
		errs <- err
	}()
	<-entered

	waiters := make([]*reqScopedResource, 3)
	for i := 0; i < 3; i++ {
		i := i
		go func() {
			var err error
			waiters[i], err = bender.Resolve[*reqScopedResource](scope)
			errs <- err
		}()
	}

	close(release)
	for _, err := range awaitAll(t, 4, errs) {
		require.NoError(t, err)
	}

	assert.Equal(t, int64(1), calls.Load())
	for _, w := range waiters {
		assert.Same(t, first, w)
	}
}

func TestDifferentScopesConstructIndependently(t *testing.T) {
	var created atomic.Int64
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*reqScopedResource](b).In(bender.RequestScope()).Register(func() *reqScopedResource {
			return &reqScopedResource{ID: created.Add(1)}
		})
	}))

	s1 := root.CreateScope()
	s2 := root.CreateScope()

	r1a := bender.MustResolve[*reqScopedResource](s1)
	r1b := bender.MustResolve[*reqScopedResource](s1)
	r2a := bender.MustResolve[*reqScopedResource](s2)
	r2b := bender.MustResolve[*reqScopedResource](s2)

	assert.Same(t, r1a, r1b)
	assert.Same(t, r2a, r2b)
	assert.NotSame(t, r1a, r2a)
	assert.Equal(t, int64(2), created.Load())
}

func TestRequestScopeProviderErrorAllowsRetry(t *testing.T) {
	var calls atomic.Int64
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*reqScopedResource](b).In(bender.RequestScope()).Register(func() (*reqScopedResource, error) {
			if calls.Add(1) == 1 {
				return nil, errors.New("temporary request error")
			}
			return &reqScopedResource{ID: 2}, nil
		})
	}))

	scope := root.CreateScope()
	_, err := bender.Resolve[*reqScopedResource](scope)
	require.Error(t, err)

	v1, err := bender.Resolve[*reqScopedResource](scope)
	require.NoError(t, err)
	v2, err := bender.Resolve[*reqScopedResource](scope)
	require.NoError(t, err)
	assert.Same(t, v1, v2)
	assert.Equal(t, int64(2), calls.Load())
}

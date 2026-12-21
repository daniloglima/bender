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

type countingRollbackResource struct {
	disposed atomic.Int64
	err      error
}

func (r *countingRollbackResource) Dispose() error {
	r.disposed.Add(1)
	return r.err
}

func TestRollbackDisposesExactlyOnce(t *testing.T) {
	scope := bender.NewCacheScope("rb-once")
	entered := make(chan struct{})
	release := make(chan struct{})
	res := &countingRollbackResource{}

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*countingRollbackResource](b).In(scope).Register(func() *countingRollbackResource {
			close(entered)
			<-release
			return res
		})
	}))

	const waiters = 4
	errs := make(chan error, waiters)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := bender.Resolve[*countingRollbackResource](c)
		errs <- err
	}()
	<-entered

	for i := 1; i < waiters; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := bender.Resolve[*countingRollbackResource](c)
			errs <- err
		}()
	}

	require.NoError(t, scope.Close())
	close(release)
	wg.Wait()
	close(errs)

	for err := range errs {
		require.ErrorIs(t, err, bender.ErrScopeDisposed)
	}
	assert.Equal(t, int64(1), res.disposed.Load())
}

func TestRollbackPreservesCleanupError(t *testing.T) {
	t.Run("provider error plus cleanup error", func(t *testing.T) {
		errProvider := errors.New("provider failed")
		errCleanup := errors.New("cleanup failed")
		res := &countingRollbackResource{err: errCleanup}

		c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*countingRollbackResource](b).In(bender.SingletonScope()).Register(func() (*countingRollbackResource, error) {
				return res, errProvider
			})
		}))

		_, err := bender.Resolve[*countingRollbackResource](c)
		require.ErrorIs(t, err, errProvider)
		require.ErrorIs(t, err, errCleanup)
		assert.Equal(t, int64(1), res.disposed.Load())
	})

	t.Run("cache close plus cleanup error", func(t *testing.T) {
		errCleanup := errors.New("rollback cleanup failed")
		res := &countingRollbackResource{err: errCleanup}
		scope := bender.NewCacheScope("rb-err")
		entered := make(chan struct{})
		release := make(chan struct{})

		c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*countingRollbackResource](b).In(scope).Register(func() *countingRollbackResource {
				close(entered)
				<-release
				return res
			})
		}))

		done := make(chan error, 1)
		go func() {
			_, err := bender.Resolve[*countingRollbackResource](c)
			done <- err
		}()
		<-entered

		require.NoError(t, scope.Close())
		close(release)

		err := awaitAll(t, 1, done)[0]
		require.ErrorIs(t, err, bender.ErrScopeDisposed)
		require.ErrorIs(t, err, errCleanup)
		assert.Equal(t, int64(1), res.disposed.Load())
	})
}

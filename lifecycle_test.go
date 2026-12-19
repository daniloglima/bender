package bender_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type singletonDisposable struct {
	disposed atomic.Int64
}

func (s *singletonDisposable) Dispose() error {
	s.disposed.Add(1)
	return nil
}

type singletonAlias interface {
	isAlias()
}

func (s *singletonDisposable) isAlias() {}

func TestSingletonDisposedByRoot(t *testing.T) {
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*singletonDisposable](b).In(bender.SingletonScope()).Register(func() *singletonDisposable {
			return &singletonDisposable{}
		})
	}))

	s := bender.MustResolve[*singletonDisposable](root)
	assert.Equal(t, int64(0), s.disposed.Load())

	require.NoError(t, root.Dispose())
	assert.Equal(t, int64(1), s.disposed.Load())
}

func TestChildDisposeDoesNotDisposeSingleton(t *testing.T) {
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*singletonDisposable](b).In(bender.SingletonScope()).Register(func() *singletonDisposable {
			return &singletonDisposable{}
		})
	}))

	child := root.CreateScope()
	s := bender.MustResolve[*singletonDisposable](child)

	require.NoError(t, child.Dispose())
	assert.Equal(t, int64(0), s.disposed.Load())

	require.NoError(t, root.Dispose())
	assert.Equal(t, int64(1), s.disposed.Load())
}

func TestSingletonDisposedExactlyOnce(t *testing.T) {
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*singletonDisposable](b).In(bender.SingletonScope()).Register(func() *singletonDisposable {
			return &singletonDisposable{}
		})
		bender.Provide[singletonAlias](b).In(bender.SingletonScope()).Register(func(s *singletonDisposable) singletonAlias {
			return s
		})
	}))

	const workers = 32
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			_ = bender.MustResolve[*singletonDisposable](root)
			_ = bender.MustResolve[singletonAlias](root)
		}()
	}
	wg.Wait()

	require.NoError(t, root.Dispose())
	s := bender.MustResolve[*singletonDisposable](root)
	assert.Equal(t, int64(1), s.disposed.Load())
}

func TestExternalInstanceOwnership(t *testing.T) {
	external := &singletonDisposable{}
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Instance(b, external)
	}))

	resolved := bender.MustResolve[*singletonDisposable](root)
	assert.Same(t, external, resolved)

	require.NoError(t, root.Dispose())
	assert.Equal(t, int64(0), external.disposed.Load())
}

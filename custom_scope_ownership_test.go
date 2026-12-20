package bender_test

import (
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type ownedCustomScope struct {
	*bender.CacheScope
}

func newOwnedCustomScope() *ownedCustomScope {
	return &ownedCustomScope{CacheScope: bender.NewCacheScope("owned")}
}

func (s *ownedCustomScope) TrackInContainer() bool {
	return true
}

type customScopedDep struct {
	disposed atomic.Int64
}

func (d *customScopedDep) Dispose() error {
	d.disposed.Add(1)
	return nil
}

func TestCustomScopeCacheAfterDispose(t *testing.T) {
	scope := newOwnedCustomScope()

	c1 := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*customScopedDep](b).In(scope).Register(func() *customScopedDep {
			return &customScopedDep{}
		})
	}))

	dep1, err := bender.Resolve[*customScopedDep](c1)
	require.NoError(t, err)
	require.NoError(t, c1.Dispose())
	assert.Equal(t, int64(1), dep1.disposed.Load())

	c2 := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*customScopedDep](b).In(scope).Register(func() *customScopedDep {
			return &customScopedDep{}
		})
	}))

	_, err = bender.Resolve[*customScopedDep](c2)
	require.ErrorIs(t, err, bender.ErrScopeDisposed)
}

func TestCustomScopeSharedOwnership(t *testing.T) {
	scope := newOwnedCustomScope()

	type depA struct{ *customScopedDep }
	type depB struct{ *customScopedDep }

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*depA](b).In(scope).Register(func() *depA {
			return &depA{&customScopedDep{}}
		})
		bender.Provide[*depB](b).In(scope).Register(func() *depB {
			return &depB{&customScopedDep{}}
		})
	}))

	a := bender.MustResolve[*depA](c)
	b := bender.MustResolve[*depB](c)

	require.NoError(t, c.Dispose())
	assert.Equal(t, int64(1), a.disposed.Load())
	assert.Equal(t, int64(1), b.disposed.Load())

	_, ok := scope.Get(bender.Key{})
	assert.False(t, ok)
}

func TestCustomScopeEvictionDisposesOnce(t *testing.T) {
	scope := newOwnedCustomScope()

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*customScopedDep](b).In(scope).Register(func() *customScopedDep {
			return &customScopedDep{}
		})
	}))

	dep := bender.MustResolve[*customScopedDep](c)
	require.NoError(t, scope.Close())
	require.NoError(t, c.Dispose())
	assert.Equal(t, int64(1), dep.disposed.Load())
}

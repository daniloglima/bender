package bender_test

import (
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSharedCustomScopeOwnership(t *testing.T) {
	scope := newOwnedCustomScope()

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*customScopedDep](b).In(scope).Register(func() *customScopedDep {
			return &customScopedDep{}
		})
	}))

	child1 := root.CreateScope()
	child2 := root.CreateScope()

	d1, err := bender.Resolve[*customScopedDep](child1)
	require.NoError(t, err)

	require.NoError(t, child1.Dispose())
	assert.Equal(t, int64(0), d1.disposed.Load())

	d2, err := bender.Resolve[*customScopedDep](child2)
	require.NoError(t, err)
	assert.Same(t, d1, d2)

	require.NoError(t, child2.Dispose())
	assert.Equal(t, int64(0), d1.disposed.Load())

	require.NoError(t, root.Dispose())
	assert.Equal(t, int64(1), d1.disposed.Load())
}

func TestCacheScopeCloseDuringInitialization(t *testing.T) {
	scope := bender.NewCacheScope("closing")
	entered := make(chan struct{})
	release := make(chan struct{})

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*customScopedDep](b).In(scope).Register(func() *customScopedDep {
			close(entered)
			<-release
			return &customScopedDep{}
		})
	}))

	done := make(chan error, 1)
	go func() {
		_, err := bender.Resolve[*customScopedDep](c)
		done <- err
	}()
	<-entered

	require.NoError(t, scope.Close())
	close(release)

	err := awaitAll(t, 1, done)[0]
	require.ErrorIs(t, err, bender.ErrScopeDisposed)
	_, ok := scope.Get(bender.Key{})
	assert.False(t, ok)
}

func TestExternalInstanceIsNotDisposedByContainer(t *testing.T) {
	scope := newOwnedCustomScope()
	ext := &customScopedDep{}

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*customScopedDep](b).In(scope).Instance(ext)
	}))

	got, err := bender.Resolve[*customScopedDep](root)
	require.NoError(t, err)
	assert.Same(t, ext, got)

	require.NoError(t, root.Dispose())
	assert.Equal(t, int64(0), ext.disposed.Load())
}

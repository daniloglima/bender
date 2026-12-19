package bender_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConcurrentCustomScopeCycle(t *testing.T) {
	scope := bender.NewCacheScope("custom")
	type gA struct{}
	type gB struct{}
	type cA struct{}
	type cB struct{}

	var barrier sync.WaitGroup
	barrier.Add(2)

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*gA](b).Register(func() *gA {
			barrier.Done()
			barrier.Wait()
			return &gA{}
		})
		bender.Provide[*gB](b).Register(func() *gB {
			barrier.Done()
			barrier.Wait()
			return &gB{}
		})
		bender.Provide[*cA](b).In(scope).Register(func(_ *gA, _ *cB) *cA { return &cA{} })
		bender.Provide[*cB](b).In(scope).Register(func(_ *gB, _ *cA) *cB { return &cB{} })
	}))

	errs := make(chan error, 2)
	go func() { _, err := bender.Resolve[*cA](c); errs <- err }()
	go func() { _, err := bender.Resolve[*cB](c); errs <- err }()

	for _, err := range awaitAll(t, 2, errs) {
		var ce bender.CycleError
		require.ErrorAs(t, err, &ce)
	}
}

func TestMixedSingletonCustomScopeCycle(t *testing.T) {
	scope := bender.NewCacheScope("mixed")
	type gA struct{}
	type gB struct{}
	type sA struct{}
	type cB struct{}

	var barrier sync.WaitGroup
	barrier.Add(2)

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*gA](b).Register(func() *gA {
			barrier.Done()
			barrier.Wait()
			return &gA{}
		})
		bender.Provide[*gB](b).Register(func() *gB {
			barrier.Done()
			barrier.Wait()
			return &gB{}
		})
		bender.Provide[*sA](b).In(bender.SingletonScope()).Register(func(_ *gA, _ *cB) *sA { return &sA{} })
		bender.Provide[*cB](b).In(scope).Register(func(_ *gB, _ *sA) *cB { return &cB{} })
	}))

	errs := make(chan error, 2)
	go func() { _, err := bender.Resolve[*sA](c); errs <- err }()
	go func() { _, err := bender.Resolve[*cB](c); errs <- err }()

	for _, err := range awaitAll(t, 2, errs) {
		var ce bender.CycleError
		require.ErrorAs(t, err, &ce)
	}
}

func TestCustomScopeNestedDependencies(t *testing.T) {
	scope := bender.NewCacheScope("nested")
	type leaf struct{ v int }
	type branch struct{ L *leaf }
	type root struct{ B *branch }

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*leaf](b).In(scope).Register(func() *leaf { return &leaf{v: 7} })
		bender.Provide[*branch](b).In(scope).Register(func(l *leaf) *branch { return &branch{L: l} })
		bender.Provide[*root](b).In(scope).Register(func(br *branch) *root { return &root{B: br} })
	}))

	r, err := bender.Resolve[*root](c)
	require.NoError(t, err)
	assert.Equal(t, 7, r.B.L.v)
	assert.Same(t, r.B, bender.MustResolve[*branch](c))
}

func TestCustomScopePanicReleasesWaiters(t *testing.T) {
	scope := bender.NewCacheScope("panic")
	type item struct{ ok bool }

	var calls atomic.Int64
	entered := make(chan struct{}, 1)
	release := make(chan struct{})

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*item](b).In(scope).Register(func() *item {
			if calls.Add(1) == 1 {
				entered <- struct{}{}
				<-release
				panic("custom boom")
			}
			return &item{ok: true}
		})
	}))

	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		_, _ = bender.Resolve[*item](c)
	}()
	<-entered

	waiter := make(chan error, 1)
	go func() {
		_, err := bender.Resolve[*item](c)
		waiter <- err
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)

	assert.Equal(t, "custom boom", <-panicked)
	err := awaitAll(t, 1, waiter)[0]
	require.Error(t, err)
	assert.True(t, errors.Is(err, bender.ErrProviderPanicked))

	got, err := bender.Resolve[*item](c)
	require.NoError(t, err)
	assert.True(t, got.ok)
}

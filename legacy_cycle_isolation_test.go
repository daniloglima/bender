package bender_test

import (
	"sync"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacyScopeConcurrentCycle(t *testing.T) {
	t.Run("same legacy scope cycle", func(t *testing.T) {
		scope := newNonAtomicLegacyScope()
		type gA struct{}
		type gB struct{}
		type lA struct{}
		type lB struct{}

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
			bender.Provide[*lA](b).In(scope).Register(func(_ *gA, _ *lB) *lA { return &lA{} })
			bender.Provide[*lB](b).In(scope).Register(func(_ *gB, _ *lA) *lB { return &lB{} })
		}))

		errs := make(chan error, 2)
		go func() { _, err := bender.Resolve[*lA](c); errs <- err }()
		go func() { _, err := bender.Resolve[*lB](c); errs <- err }()

		for _, err := range awaitAll(t, 2, errs) {
			var ce bender.CycleError
			require.ErrorAs(t, err, &ce)
		}
	})

	t.Run("mixed singleton and legacy scope cycle", func(t *testing.T) {
		scope := newNonAtomicLegacyScope()
		type gA struct{}
		type gB struct{}
		type sA struct{}
		type lB struct{}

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
			bender.Provide[*sA](b).In(bender.SingletonScope()).Register(func(_ *gA, _ *lB) *sA { return &sA{} })
			bender.Provide[*lB](b).In(scope).Register(func(_ *gB, _ *sA) *lB { return &lB{} })
		}))

		errs := make(chan error, 2)
		go func() { _, err := bender.Resolve[*sA](c); errs <- err }()
		go func() { _, err := bender.Resolve[*lB](c); errs <- err }()

		for _, err := range awaitAll(t, 2, errs) {
			var ce bender.CycleError
			require.ErrorAs(t, err, &ce)
		}
	})
}

type nonComparableScope struct {
	cache map[bender.Key]any
}

func (s nonComparableScope) Get(k bender.Key) (any, bool) {
	v, ok := s.cache[k]
	return v, ok
}

func (s nonComparableScope) Set(k bender.Key, v any) {
	s.cache[k] = v
}

func (s nonComparableScope) String() string { return "non-comparable" }

func TestLegacyScopeNonComparablePolicy(t *testing.T) {
	scope := nonComparableScope{cache: make(map[bender.Key]any)}
	type item struct{ v int }

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*item](b).In(scope).Register(func() *item { return &item{v: 42} })
	}))

	v1 := bender.MustResolve[*item](c)
	v2 := bender.MustResolve[*item](c)
	assert.Same(t, v1, v2)
}

func TestCacheScopeCrossRuntimeRejected(t *testing.T) {
	scope := bender.NewCacheScope("shared-between-roots")
	type item struct{}

	mod := bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*item](b).In(scope).Register(func() *item { return &item{} })
	})

	r1 := bender.New(mod)
	r2 := bender.New(mod)

	_, err := bender.Resolve[*item](r1)
	require.NoError(t, err)

	_, err = bender.Resolve[*item](r2)
	require.ErrorIs(t, err, bender.ErrForeignScope)
}

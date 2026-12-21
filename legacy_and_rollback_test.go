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

type nonAtomicLegacyScope struct {
	mu    sync.Mutex
	cache map[bender.Key]any
}

func newNonAtomicLegacyScope() *nonAtomicLegacyScope {
	return &nonAtomicLegacyScope{cache: make(map[bender.Key]any)}
}

func (s *nonAtomicLegacyScope) Get(key bender.Key) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.cache[key]
	return v, ok
}

func (s *nonAtomicLegacyScope) Set(key bender.Key, instance any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache[key] = instance
}

func (s *nonAtomicLegacyScope) String() string { return "legacy-non-atomic" }

func TestLegacyCustomScopeConcurrentInitialization(t *testing.T) {
	scope := newNonAtomicLegacyScope()
	var created atomic.Int64
	type item struct{ id int64 }

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*item](b).In(scope).Register(func() *item {
			return &item{id: created.Add(1)}
		})
	}))

	const workers = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	results := make([]*item, workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			<-start
			results[i] = bender.MustResolve[*item](c)
		}()
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int64(1), created.Load())
	for i := 1; i < workers; i++ {
		assert.Same(t, results[0], results[i])
	}
}

func TestLegacyScopeCrossRuntimeIsolation(t *testing.T) {
	type sharedPolicy struct{ id string }
	pol := bender.PolicyScope(&namedConstPolicy{name: "iso", part: "same"})

	var next atomic.Int64
	type item struct{ id int64 }
	mod := bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*item](b).In(pol).Register(func() *item {
			return &item{id: next.Add(1)}
		})
	})

	r1 := bender.New(mod)
	r2 := bender.New(mod)

	v1 := bender.MustResolve[*item](r1)
	v2 := bender.MustResolve[*item](r2)
	assert.NotSame(t, v1, v2)
	_ = sharedPolicy{}
}

type rollbackProbe struct {
	disposed atomic.Int64
}

func (p *rollbackProbe) Dispose() error {
	p.disposed.Add(1)
	return nil
}

func TestCacheCloseDuringProviderCreation(t *testing.T) {
	scope := bender.NewCacheScope("close-during-create")
	entered := make(chan struct{})
	release := make(chan struct{})
	var created *rollbackProbe

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*rollbackProbe](b).In(scope).Register(func() *rollbackProbe {
			close(entered)
			<-release
			created = &rollbackProbe{}
			return created
		})
	}))

	done := make(chan error, 1)
	go func() {
		_, err := bender.Resolve[*rollbackProbe](c)
		done <- err
	}()
	<-entered

	require.NoError(t, scope.Close())
	close(release)

	err := awaitAll(t, 1, done)[0]
	require.ErrorIs(t, err, bender.ErrScopeDisposed)
	require.NotNil(t, created)
	assert.Equal(t, int64(1), created.disposed.Load())
}

func TestProviderCleanupWhenCachePublicationFails(t *testing.T) {
	var created *rollbackProbe
	expectedErr := errors.New("provider failed after creating resource")

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*rollbackProbe](b).In(bender.SingletonScope()).Register(func() (*rollbackProbe, error) {
			created = &rollbackProbe{}
			return created, expectedErr
		})
	}))

	_, err := bender.Resolve[*rollbackProbe](c)
	require.ErrorIs(t, err, expectedErr)
	require.NotNil(t, created)
	assert.Equal(t, int64(1), created.disposed.Load())
}

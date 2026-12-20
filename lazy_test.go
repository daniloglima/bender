package bender_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProviderOf(t *testing.T) {
	container := bender.New(
		bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*Database](b).
				In(bender.SingletonScope()).
				Register(func() *Database { return &Database{ConnectionString: "dsn"} })
		}),
	)

	provider, err := bender.ProviderOf[*Database](container)
	require.NoError(t, err)

	db, err := provider()
	require.NoError(t, err)
	assert.Equal(t, "dsn", db.ConnectionString)
}

func TestProviderNamedFunc(t *testing.T) {
	type Client struct{ Name string }

	container := bender.New(
		bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*Client](b).Named("read").Register(func() *Client { return &Client{Name: "read"} })
			bender.Provide[*Client](b).Named("write").Register(func() *Client { return &Client{Name: "write"} })
		}),
	)

	provider := bender.ProviderNamedFunc[*Client](container)

	read, err := provider("read")
	require.NoError(t, err)
	assert.Equal(t, "read", read.Name)
}

func TestLazyProviderScopeIsolation(t *testing.T) {
	type RequestID struct {
		Value int
	}
	type Service struct {
		factory bender.ScopedProvider[*RequestID]
	}

	next := 0
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*RequestID](b).In(bender.RequestScope()).Register(func() *RequestID {
			next++
			return &RequestID{Value: next}
		})
		bender.Provide[bender.ScopedProvider[*RequestID]](b).In(bender.SingletonScope()).Register(func(c *bender.Container) bender.ScopedProvider[*RequestID] {
			return bender.ScopedProviderFunc[*RequestID](c)
		})
		bender.Provide[*Service](b).In(bender.SingletonScope()).Register(func(f bender.ScopedProvider[*RequestID]) *Service {
			return &Service{factory: f}
		})
	}))

	svc := bender.MustResolve[*Service](root)
	s1 := root.CreateScope()
	s2 := root.CreateScope()

	id1a, err := svc.factory(s1)
	require.NoError(t, err)
	id1b, err := svc.factory(s1)
	require.NoError(t, err)
	id2, err := svc.factory(s2)
	require.NoError(t, err)

	assert.Same(t, id1a, id1b)
	assert.NotSame(t, id1a, id2)
	assert.Equal(t, 1, id1a.Value)
	assert.Equal(t, 2, id2.Value)
}

func TestLazyProviderRejectsDisposedScope(t *testing.T) {
	type ReqDep struct{}
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*ReqDep](b).In(bender.RequestScope()).Register(func() *ReqDep { return &ReqDep{} })
		bender.Provide[bender.ScopedProvider[*ReqDep]](b).In(bender.SingletonScope()).Register(func(c *bender.Container) bender.ScopedProvider[*ReqDep] {
			return bender.ScopedProviderFunc[*ReqDep](c)
		})
	}))

	factory := bender.MustResolve[bender.ScopedProvider[*ReqDep]](root)
	scope := root.CreateScope()
	require.NoError(t, scope.Dispose())

	_, err := factory(scope)
	require.ErrorIs(t, err, bender.ErrContainerDisposed)

	_, err = factory(nil)
	require.ErrorIs(t, err, bender.ErrScopeRequired)
}

func TestLazyProviderRejectsForeignRoot(t *testing.T) {
	type ReqDep struct{}
	mod := bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*ReqDep](b).In(bender.RequestScope()).Register(func() *ReqDep { return &ReqDep{} })
		bender.Provide[bender.ScopedProvider[*ReqDep]](b).In(bender.SingletonScope()).Register(func(c *bender.Container) bender.ScopedProvider[*ReqDep] {
			return bender.ScopedProviderFunc[*ReqDep](c)
		})
	})

	root1 := bender.New(mod)
	root2 := bender.New(mod)

	factory := bender.MustResolve[bender.ScopedProvider[*ReqDep]](root1)
	foreignScope := root2.CreateScope()

	_, err := factory(foreignScope)
	require.ErrorIs(t, err, bender.ErrForeignScope)
}

func TestLegacyLazySingletonResolution(t *testing.T) {
	type Shared struct{}
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*Shared](b).In(bender.SingletonScope()).Register(func() *Shared { return &Shared{} })
		bender.Provide[bender.LazyProvider[*Shared]](b).In(bender.SingletonScope()).Register(func(c *bender.Container) bender.LazyProvider[*Shared] {
			return bender.ProviderFunc[*Shared](c)
		})
	}))

	lazy := bender.MustResolve[bender.LazyProvider[*Shared]](root)
	a, err := lazy()
	require.NoError(t, err)
	b, err := lazy()
	require.NoError(t, err)
	assert.Same(t, a, b)
}

func TestLegacyLazyProviderRejectsRootRequestInStrictMode(t *testing.T) {
	type ReqDep struct{}
	root := bender.NewWithOptions(
		[]bender.ContainerOption{bender.WithStrictScopes()},
		bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*ReqDep](b).In(bender.RequestScope()).Register(func() *ReqDep { return &ReqDep{} })
			bender.Provide[bender.LazyProvider[*ReqDep]](b).In(bender.SingletonScope()).Register(func(c *bender.Container) bender.LazyProvider[*ReqDep] {
				return bender.ProviderFunc[*ReqDep](c)
			})
		}),
	)

	lazy := bender.MustResolve[bender.LazyProvider[*ReqDep]](root)
	_, err := lazy()
	require.ErrorIs(t, err, bender.ErrScopeRequired)
}

func TestScopedProviderIsolatesConcurrentRequests(t *testing.T) {
	type ReqDep struct{ ID int64 }
	var next atomic.Int64

	root := bender.NewWithOptions(
		[]bender.ContainerOption{bender.WithStrictScopes()},
		bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*ReqDep](b).In(bender.RequestScope()).Register(func() *ReqDep {
				return &ReqDep{ID: next.Add(1)}
			})
			bender.Provide[bender.ScopedProvider[*ReqDep]](b).In(bender.SingletonScope()).Register(func(c *bender.Container) bender.ScopedProvider[*ReqDep] {
				return bender.ScopedProviderFunc[*ReqDep](c)
			})
		}),
	)

	require.NoError(t, root.Validate())
	factory := bender.MustResolve[bender.ScopedProvider[*ReqDep]](root)

	const workers = 32
	results := make([]*ReqDep, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			s := root.CreateScope()
			defer func() { _ = s.Dispose() }()
			a, err := factory(s)
			require.NoError(t, err)
			b, err := factory(s)
			require.NoError(t, err)
			assert.Same(t, a, b)
			results[i] = a
		}()
	}
	wg.Wait()

	seen := make(map[*ReqDep]bool, workers)
	for _, r := range results {
		assert.False(t, seen[r])
		seen[r] = true
	}
}

func TestScopedProviderRejectsDisposedAndForeignScopes(t *testing.T) {
	type ReqDep struct{}
	mod := bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*ReqDep](b).In(bender.RequestScope()).Register(func() *ReqDep { return &ReqDep{} })
		bender.Provide[bender.ScopedProvider[*ReqDep]](b).In(bender.SingletonScope()).Register(func(c *bender.Container) bender.ScopedProvider[*ReqDep] {
			return bender.ScopedProviderFunc[*ReqDep](c)
		})
	})

	root1 := bender.NewWithOptions([]bender.ContainerOption{bender.WithStrictScopes()}, mod)
	root2 := bender.NewWithOptions([]bender.ContainerOption{bender.WithStrictScopes()}, mod)

	factory := bender.MustResolve[bender.ScopedProvider[*ReqDep]](root1)

	disposed := root1.CreateScope()
	require.NoError(t, disposed.Dispose())
	_, err := factory(disposed)
	require.ErrorIs(t, err, bender.ErrContainerDisposed)

	foreign := root2.CreateScope()
	_, err = factory(foreign)
	require.ErrorIs(t, err, bender.ErrForeignScope)
}

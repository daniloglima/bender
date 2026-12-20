package bender_test

import (
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type TenantScope struct {
	*bender.CacheScope
}

func NewTenantScope() *TenantScope {
	return &TenantScope{CacheScope: bender.NewCacheScope("tenant")}
}

type tenantRepo struct{}
type tenantService struct{ Repo *tenantRepo }

func TestAtomicScopeNestedDependencies(t *testing.T) {
	scope := NewTenantScope()
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*tenantRepo](b).In(scope).Register(func() *tenantRepo { return &tenantRepo{} })
		bender.Provide[*tenantService](b).In(scope).Register(func(r *tenantRepo) *tenantService {
			return &tenantService{Repo: r}
		})
	}))

	errs := make(chan error, 1)
	var svc *tenantService
	go func() {
		var err error
		svc, err = bender.Resolve[*tenantService](c)
		errs <- err
	}()
	require.NoError(t, awaitAll(t, 1, errs)[0])
	assert.Same(t, svc.Repo, bender.MustResolve[*tenantRepo](c))
	assert.Same(t, svc, bender.MustResolve[*tenantService](c))
}

func TestAtomicScopeConcurrentSameKey(t *testing.T) {
	scope := NewTenantScope()
	var built atomic.Int64
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*tenantRepo](b).In(scope).Register(func() *tenantRepo {
			built.Add(1)
			return &tenantRepo{}
		})
	}))

	const workers = 64
	start := make(chan struct{})
	errs := make(chan error, workers)
	results := make([]*tenantRepo, workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			<-start
			var err error
			results[i], err = bender.Resolve[*tenantRepo](c)
			errs <- err
		}()
	}
	close(start)
	for _, err := range awaitAll(t, workers, errs) {
		require.NoError(t, err)
	}
	assert.Equal(t, int64(1), built.Load())
	for i := 1; i < workers; i++ {
		assert.Same(t, results[0], results[i])
	}
}

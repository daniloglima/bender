package bender_test

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type workspacePolicy struct {
	id       string
	lifetime bender.LifetimeDescriptor
}

func (p *workspacePolicy) Name() string {
	return "workspace"
}

func (p *workspacePolicy) Partition(_ *bender.ScopeContext, _ bender.BindingMetadata) (string, error) {
	return p.id, nil
}

func (p *workspacePolicy) Lifetime() bender.LifetimeDescriptor {
	return p.lifetime
}

type policyResource struct {
	id       int64
	disposed atomic.Int64
}

func (r *policyResource) Dispose() error {
	r.disposed.Add(1)
	return nil
}

func TestScopePolicyIsolationAcrossWorkspacesAndRoots(t *testing.T) {
	var next atomic.Int64
	wsA := bender.PolicyScope(&workspacePolicy{
		id:       "ws-a",
		lifetime: bender.LifetimeDescriptor{Kind: bender.LifetimeCustom, Name: "workspace"},
	})
	wsB := bender.PolicyScope(&workspacePolicy{
		id:       "ws-b",
		lifetime: bender.LifetimeDescriptor{Kind: bender.LifetimeCustom, Name: "workspace"},
	})

	mod := bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*policyResource](b).Named("a").In(wsA).Register(func() *policyResource {
			return &policyResource{id: next.Add(1)}
		})
		bender.Provide[*policyResource](b).Named("b").In(wsB).Register(func() *policyResource {
			return &policyResource{id: next.Add(1)}
		})
	})

	root1 := bender.New(mod)
	root2 := bender.New(mod)

	r1a := bender.MustResolveNamed[*policyResource](root1.CreateScope(), "a")
	r1a2 := bender.MustResolveNamed[*policyResource](root1.CreateScope(), "a")
	r1b := bender.MustResolveNamed[*policyResource](root1.CreateScope(), "b")
	r2a := bender.MustResolveNamed[*policyResource](root2.CreateScope(), "a")

	assert.Same(t, r1a, r1a2)
	assert.NotSame(t, r1a, r1b)
	assert.NotSame(t, r1a, r2a)

	require.NoError(t, root1.Dispose())
	assert.Equal(t, int64(1), r1a.disposed.Load())
	assert.Equal(t, int64(1), r1b.disposed.Load())
	assert.Equal(t, int64(0), r2a.disposed.Load())

	require.NoError(t, root2.Dispose())
	assert.Equal(t, int64(1), r2a.disposed.Load())
}

type requestPartitionPolicy struct{}

func (p *requestPartitionPolicy) Name() string {
	return "req-policy"
}

func (p *requestPartitionPolicy) Partition(ctx *bender.ScopeContext, _ bender.BindingMetadata) (string, error) {
	return fmt.Sprintf("scope-%d", ctx.ID()), nil
}

func (p *requestPartitionPolicy) Lifetime() bender.LifetimeDescriptor {
	return bender.LifetimeDescriptor{Kind: bender.LifetimeRequest, Name: "req-policy"}
}

func TestScopePolicyRequestLifetimeAndConcurrentAccess(t *testing.T) {
	var next atomic.Int64
	pol := bender.PolicyScope(&requestPartitionPolicy{})

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*policyResource](b).In(pol).Register(func() *policyResource {
			return &policyResource{id: next.Add(1)}
		})
	}))

	s1 := root.CreateScope()
	s2 := root.CreateScope()

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers * 2)
	res1 := make([]*policyResource, workers)
	res2 := make([]*policyResource, workers)

	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			res1[i] = bender.MustResolve[*policyResource](s1)
		}()
		go func() {
			defer wg.Done()
			res2[i] = bender.MustResolve[*policyResource](s2)
		}()
	}
	wg.Wait()

	for i := 1; i < workers; i++ {
		assert.Same(t, res1[0], res1[i])
		assert.Same(t, res2[0], res2[i])
	}
	assert.NotSame(t, res1[0], res2[0])

	require.NoError(t, s1.Dispose())
	assert.Equal(t, int64(1), res1[0].disposed.Load())
	assert.Equal(t, int64(0), res2[0].disposed.Load())

	require.NoError(t, root.Dispose())
	assert.Equal(t, int64(1), res2[0].disposed.Load())
}

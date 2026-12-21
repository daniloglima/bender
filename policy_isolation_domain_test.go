package bender_test

import (
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type domainPolicy struct {
	name      string
	domain    string
	kind      bender.Lifetime
	part      string
	partFn    func(ctx *bender.ScopeContext) (string, error)
	partition bool
}

func (p *domainPolicy) Name() string { return p.name }

func (p *domainPolicy) Partition(ctx *bender.ScopeContext, _ bender.BindingMetadata) (string, error) {
	if p.partFn != nil {
		return p.partFn(ctx)
	}
	return p.part, nil
}

func (p *domainPolicy) Lifetime() bender.LifetimeDescriptor {
	return bender.LifetimeDescriptor{
		Kind:            p.kind,
		Name:            p.name,
		IsolationDomain: p.domain,
		Partitioned:     p.partition,
	}
}

func TestPolicyApplicationLifetimePartition(t *testing.T) {
	var tenant atomic.Value
	tenant.Store("t1")

	pol := bender.PolicyScope(&domainPolicy{
		name:      "tenant-app",
		domain:    "tenant",
		kind:      bender.LifetimeApplication,
		partition: true,
		partFn: func(_ *bender.ScopeContext) (string, error) {
			return tenant.Load().(string), nil
		},
	})

	type svc struct{ tenant string }
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*svc](b).In(pol).Register(func() *svc {
			return &svc{tenant: tenant.Load().(string)}
		})
	}))

	v1a, err := bender.Resolve[*svc](root.CreateScope())
	require.NoError(t, err)
	v1b, err := bender.Resolve[*svc](root.CreateScope())
	require.NoError(t, err)
	assert.Same(t, v1a, v1b)
	assert.Equal(t, "t1", v1a.tenant)

	tenant.Store("t2")
	v2, err := bender.Resolve[*svc](root.CreateScope())
	require.NoError(t, err)
	assert.NotSame(t, v1a, v2)
	assert.Equal(t, "t2", v2.tenant)
}

func TestPolicyRequestLifetimePartition(t *testing.T) {
	var next atomic.Int64
	pol := bender.PolicyScope(&domainPolicy{
		name:      "req-part",
		domain:    "request-user",
		kind:      bender.LifetimeRequest,
		partition: true,
		partFn: func(ctx *bender.ScopeContext) (string, error) {
			return fmt.Sprintf("ctx-%d", ctx.ID()), nil
		},
	})

	type reqObj struct{ id int64 }
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*reqObj](b).In(pol).Register(func() *reqObj {
			return &reqObj{id: next.Add(1)}
		})
	}))

	s1 := root.CreateScope()
	s2 := root.CreateScope()

	a1 := bender.MustResolve[*reqObj](s1)
	a2 := bender.MustResolve[*reqObj](s1)
	b1 := bender.MustResolve[*reqObj](s2)

	assert.Same(t, a1, a2)
	assert.NotSame(t, a1, b1)
}

func TestPolicyPartitionErrorPropagation(t *testing.T) {
	errPart := errors.New("missing tenant header")

	for _, kind := range []bender.Lifetime{bender.LifetimeApplication, bender.LifetimeRequest, bender.LifetimeTransient, bender.LifetimeCustom} {
		pol := bender.PolicyScope(&domainPolicy{
			name:      "err-pol",
			domain:    "err",
			kind:      kind,
			partition: true,
			partFn: func(_ *bender.ScopeContext) (string, error) {
				return "", errPart
			},
		})

		type item struct{}
		root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*item](b).In(pol).Register(func() *item { return &item{} })
		}))

		_, err := bender.Resolve[*item](root.CreateScope())
		require.ErrorIs(t, err, errPart)
	}
}

func TestSingletonCannotCapturePartitionedScope(t *testing.T) {
	wsPol := bender.PolicyScope(&domainPolicy{
		name:      "ws-part",
		domain:    "workspace",
		kind:      bender.LifetimeCustom,
		part:      "ws-1",
		partition: true,
	})

	type wsSvc struct{}
	type trWrap struct{ S *wsSvc }
	type globalSingleton struct{ W *trWrap }

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*wsSvc](b).In(wsPol).Register(func() *wsSvc { return &wsSvc{} })
		bender.Provide[*trWrap](b).Register(func(s *wsSvc) *trWrap { return &trWrap{S: s} })
		bender.Provide[*globalSingleton](b).In(bender.SingletonScope()).Register(func(w *trWrap) *globalSingleton {
			return &globalSingleton{W: w}
		})
	}))

	var ce bender.CaptiveDependencyError
	require.ErrorAs(t, root.Validate(), &ce)

	_, err := bender.Resolve[*globalSingleton](root.CreateScope())
	require.ErrorAs(t, err, &ce)
}

func TestCrossPartitionCaptiveDependency(t *testing.T) {
	t.Run("distinct domains rejected statically", func(t *testing.T) {
		polA := bender.PolicyScope(&domainPolicy{
			name:      "ws-a",
			domain:    "workspace-a",
			kind:      bender.LifetimeCustom,
			part:      "a",
			partition: true,
		})
		polB := bender.PolicyScope(&domainPolicy{
			name:      "ws-b",
			domain:    "workspace-b",
			kind:      bender.LifetimeCustom,
			part:      "b",
			partition: true,
		})

		type depB struct{}
		type consumerA struct{ B *depB }

		root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*depB](b).In(polB).Register(func() *depB { return &depB{} })
			bender.Provide[*consumerA](b).In(polA).Register(func(d *depB) *consumerA { return &consumerA{B: d} })
		}))

		var ce bender.CaptiveDependencyError
		require.ErrorAs(t, root.Validate(), &ce)

		_, err := bender.Resolve[*consumerA](root.CreateScope())
		require.ErrorAs(t, err, &ce)
	})

	t.Run("same domain different partitions rejected dynamically", func(t *testing.T) {
		polA := bender.PolicyScope(&domainPolicy{
			name:      "ws-1",
			domain:    "workspace",
			kind:      bender.LifetimeCustom,
			part:      "ws-1",
			partition: true,
		})
		polB := bender.PolicyScope(&domainPolicy{
			name:      "ws-2",
			domain:    "workspace",
			kind:      bender.LifetimeCustom,
			part:      "ws-2",
			partition: true,
		})

		type depB struct{}
		type consumerA struct{ B *depB }

		root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*depB](b).In(polB).Register(func() *depB { return &depB{} })
			bender.Provide[*consumerA](b).In(polA).Register(func(d *depB) *consumerA { return &consumerA{B: d} })
		}))

		_, err := bender.Resolve[*consumerA](root.CreateScope())
		var ce bender.CaptiveDependencyError
		require.ErrorAs(t, err, &ce)
	})
}

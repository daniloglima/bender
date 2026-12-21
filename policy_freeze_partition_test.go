package bender_test

import (
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mutablePolicy struct {
	kind atomic.Uint32
}

func (p *mutablePolicy) Name() string { return "mutable" }
func (p *mutablePolicy) Partition(_ *bender.ScopeContext, _ bender.BindingMetadata) (string, error) {
	return "fixed", nil
}
func (p *mutablePolicy) Lifetime() bender.LifetimeDescriptor {
	return bender.LifetimeDescriptor{Kind: bender.Lifetime(p.kind.Load()), Name: "mutable"}
}

func TestScopePolicyMutationAfterFreeze(t *testing.T) {
	pol := &mutablePolicy{}
	pol.kind.Store(uint32(bender.LifetimeCustom))
	scope := bender.PolicyScope(pol)

	type item struct{ v int }
	var calls atomic.Int64

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*item](b).In(scope).Register(func() *item {
			return &item{v: int(calls.Add(1))}
		})
	}))

	pol.kind.Store(uint32(bender.LifetimeTransient))

	s1 := root.CreateScope()
	s2 := root.CreateScope()
	a := bender.MustResolve[*item](s1)
	b := bender.MustResolve[*item](s2)
	assert.Same(t, a, b)
	assert.Equal(t, int64(1), calls.Load())
}

type namedConstPolicy struct {
	name string
	part string
}

func (p *namedConstPolicy) Name() string { return p.name }
func (p *namedConstPolicy) Partition(_ *bender.ScopeContext, _ bender.BindingMetadata) (string, error) {
	return p.part, nil
}
func (p *namedConstPolicy) Lifetime() bender.LifetimeDescriptor {
	return bender.LifetimeDescriptor{Kind: bender.LifetimeCustom, Name: p.name}
}

func TestDistinctPoliciesWithSamePartitionName(t *testing.T) {
	p1 := bender.PolicyScope(&namedConstPolicy{name: "same", part: "shared"})
	p2 := bender.PolicyScope(&namedConstPolicy{name: "same", part: "shared"})

	type item struct{ tag string }
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*item](b).Named("1").In(p1).Register(func() *item { return &item{tag: "one"} })
		bender.Provide[*item](b).Named("2").In(p2).Register(func() *item { return &item{tag: "two"} })
	}))

	v1 := bender.MustResolveNamed[*item](root, "1")
	v2 := bender.MustResolveNamed[*item](root, "2")
	assert.Equal(t, "one", v1.tag)
	assert.Equal(t, "two", v2.tag)
	assert.NotSame(t, v1, v2)
}

func TestPartitionKeyDelimiterCollision(t *testing.T) {
	p1 := bender.PolicyScope(&namedConstPolicy{name: "a:b", part: "c"})
	p2 := bender.PolicyScope(&namedConstPolicy{name: "a", part: "b:c"})

	type item struct{ tag string }
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*item](b).Named("1").In(p1).Register(func() *item { return &item{tag: "left"} })
		bender.Provide[*item](b).Named("2").In(p2).Register(func() *item { return &item{tag: "right"} })
	}))

	v1, err := bender.ResolveNamed[*item](root, "1")
	require.NoError(t, err)
	v2, err := bender.ResolveNamed[*item](root, "2")
	require.NoError(t, err)
	assert.NotSame(t, v1, v2)
	assert.Equal(t, "left", v1.tag)
	assert.Equal(t, "right", v2.tag)
}

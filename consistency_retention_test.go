package bender

import (
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type structWithAnyDisposable struct {
	payload  any
	disposed *atomic.Int64
}

func (d structWithAnyDisposable) Dispose() error {
	d.disposed.Add(1)
	return nil
}

type nonComparableScopeWithDisposable struct {
	tags []string
}

func (s nonComparableScopeWithDisposable) Get(_ Key) (any, bool) { return nil, false }
func (s nonComparableScopeWithDisposable) Set(_ Key, _ any)      {}
func (s nonComparableScopeWithDisposable) String() string        { return "non-comp" }
func (s nonComparableScopeWithDisposable) TrackInContainer() bool {
	return true
}
func (s nonComparableScopeWithDisposable) Close() error { return nil }

func TestNonComparableDisposablePayload(t *testing.T) {
	var disposed atomic.Int64
	scope := nonComparableScopeWithDisposable{tags: []string{"a", "b"}}

	c := New(ModuleFunc(func(b *Binder) {
		Provide[Disposable](b).In(SingletonScope()).Register(func() Disposable {
			return structWithAnyDisposable{payload: []int{1, 2, 3}, disposed: &disposed}
		})
		Provide[int](b).In(scope).Register(func() int { return 7 })
	}))

	require.NotPanics(t, func() {
		_ = MustResolve[Disposable](c)
		_ = MustResolve[int](c)
	})
	require.NoError(t, c.Dispose())
	assert.Equal(t, int64(1), disposed.Load())
}

type mutableNamePolicy struct {
	name atomic.Value
}

func (p *mutableNamePolicy) Name() string {
	return p.name.Load().(string)
}

func (p *mutableNamePolicy) Partition(_ *ScopeContext, _ BindingMetadata) (string, error) {
	return "fixed", nil
}

func (p *mutableNamePolicy) Lifetime() LifetimeDescriptor {
	return LifetimeDescriptor{Kind: LifetimeCustom, IsolationDomain: "mut-name", Partitioned: true}
}

func TestPolicyNameMutationAfterFreeze(t *testing.T) {
	pol := &mutableNamePolicy{}
	pol.name.Store("initial")
	scope := PolicyScope(pol)

	type item struct{ v int }
	var calls atomic.Int64

	root := New(ModuleFunc(func(b *Binder) {
		Provide[*item](b).In(scope).Register(func() *item {
			return &item{v: int(calls.Add(1))}
		})
	}))

	v1 := MustResolve[*item](root)
	pol.name.Store("mutated")
	v2 := MustResolve[*item](root)

	assert.Same(t, v1, v2)
	assert.Equal(t, int64(1), calls.Load())
}

type retentionPolicy struct {
	part atomic.Value
}

func (p *retentionPolicy) Name() string { return "retention" }
func (p *retentionPolicy) Partition(_ *ScopeContext, _ BindingMetadata) (string, error) {
	return p.part.Load().(string), nil
}
func (p *retentionPolicy) Lifetime() LifetimeDescriptor {
	return LifetimeDescriptor{Kind: LifetimeCustom, Name: "retention", IsolationDomain: "retention", Partitioned: true}
}

func TestPolicyPartitionRetention(t *testing.T) {
	pol := &retentionPolicy{}
	pol.part.Store("p1")
	scope := PolicyScope(pol)

	type item struct{ tag string }
	root := New(ModuleFunc(func(b *Binder) {
		Provide[*item](b).In(scope).Register(func() *item {
			return &item{tag: pol.part.Load().(string)}
		})
	}))

	_ = MustResolve[*item](root)
	pol.part.Store("p2")
	_ = MustResolve[*item](root)

	root.scope.mu.Lock()
	count := len(root.scope.policies)
	root.scope.mu.Unlock()
	assert.Equal(t, 2, count)

	require.NoError(t, root.Dispose())
	root.scope.mu.Lock()
	after := root.scope.policies
	root.scope.mu.Unlock()
	assert.Nil(t, after)
}

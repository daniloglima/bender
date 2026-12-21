package bender

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type descReqItem struct {
	disposed atomic.Int64
}

func (d *descReqItem) Dispose() error {
	d.disposed.Add(1)
	return nil
}

func TestParentDisposeClosesDescendantCaches(t *testing.T) {
	pol := PolicyScope(&requestPartitionPolicyTest{})
	root := New(ModuleFunc(func(b *Binder) {
		Provide[*descReqItem](b).Named("req").In(RequestScope()).Register(func() *descReqItem {
			return &descReqItem{}
		})
		Provide[*descReqItem](b).Named("pol").In(pol).Register(func() *descReqItem {
			return &descReqItem{}
		})
	}))

	child := root.CreateScope()
	grand := child.CreateScope()

	r1 := MustResolveNamed[*descReqItem](child, "req")
	r2 := MustResolveNamed[*descReqItem](grand, "req")
	p1 := MustResolveNamed[*descReqItem](grand, "pol")

	var wg sync.WaitGroup
	wg.Add(2)
	errs := make([]error, 2)
	go func() {
		defer wg.Done()
		errs[0] = root.Dispose()
	}()
	go func() {
		defer wg.Done()
		errs[1] = child.Dispose()
	}()
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	assert.Equal(t, int64(1), r1.disposed.Load())
	assert.Equal(t, int64(1), r2.disposed.Load())
	assert.Equal(t, int64(1), p1.disposed.Load())

	_, ok := child.scope.scoped.get(keyOfType(typeOf[*descReqItem](), "req"))
	assert.False(t, ok)
	_, ok = grand.scope.scoped.get(keyOfType(typeOf[*descReqItem](), "req"))
	assert.False(t, ok)

	child.scope.mu.Lock()
	grandPolicies := grand.scope.policies
	child.scope.mu.Unlock()
	assert.Nil(t, grandPolicies)
	assert.True(t, child.scope.scoped.closed)
	assert.True(t, grand.scope.scoped.closed)
}

type requestPartitionPolicyTest struct{}

func (p *requestPartitionPolicyTest) Name() string { return "desc-pol" }
func (p *requestPartitionPolicyTest) Partition(ctx *ScopeContext, _ BindingMetadata) (string, error) {
	return "p", nil
}
func (p *requestPartitionPolicyTest) Lifetime() LifetimeDescriptor {
	return LifetimeDescriptor{Kind: LifetimeRequest, Name: "desc-pol"}
}

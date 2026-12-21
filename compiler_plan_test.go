package bender

import (
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompiledGraphBuildsPlansWithoutRunningProviders(t *testing.T) {
	var called atomic.Int64
	type leaf struct{ v int }
	type mid struct{ L *leaf }
	type top struct{ M *mid }

	root := New(ModuleFunc(func(b *Binder) {
		Provide[*leaf](b).In(SingletonScope()).Register(func() *leaf {
			called.Add(1)
			return &leaf{v: 10}
		})
		Provide[*mid](b).In(RequestScope()).Register(func(l *leaf) *mid {
			called.Add(1)
			return &mid{L: l}
		})
		Provide[*top](b).Register(func(m *mid) *top {
			called.Add(1)
			return &top{M: m}
		})
	}))

	assert.Equal(t, int64(0), called.Load())
	require.NoError(t, root.Validate())
	assert.Equal(t, int64(0), called.Load())

	topPlan, ok := root.runtime.graph.planForKey(keyOfType(typeOf[*top](), ""))
	require.True(t, ok)
	require.Len(t, topPlan.Dependencies, 1)
	assert.Greater(t, topPlan.Dependencies[0], BindingID(0))

	midPlan, ok := root.runtime.graph.planForID(topPlan.Dependencies[0])
	require.True(t, ok)
	assert.Equal(t, LifetimeRequest, midPlan.Binding.lifetime)
	require.Len(t, midPlan.Dependencies, 1)

	leafPlan, ok := root.runtime.graph.planForID(midPlan.Dependencies[0])
	require.True(t, ok)
	assert.Equal(t, LifetimeApplication, leafPlan.Binding.lifetime)

	got, err := Resolve[*top](root.CreateScope())
	require.NoError(t, err)
	assert.Equal(t, 10, got.M.L.v)
	assert.Equal(t, int64(3), called.Load())
}

func TestCompiledGraphValidatesStaticCyclesAndMissing(t *testing.T) {
	type a struct{}
	type b struct{}
	type missing struct{}

	c := New(ModuleFunc(func(binder *Binder) {
		Provide[*a](binder).Register(func(_ *b) *a { return &a{} })
		Provide[*b](binder).Register(func(_ *a, _ *missing) *b { return &b{} })
	}))

	err := c.Validate()
	var ce CycleError
	require.ErrorAs(t, err, &ce)
	var mbe MissingBindingError
	require.ErrorAs(t, err, &mbe)
}

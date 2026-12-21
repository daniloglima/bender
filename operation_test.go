package bender

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWaitGraphIsolatedPerRuntime(t *testing.T) {
	type slowA struct{}
	type fastB struct{}

	entered := make(chan struct{})
	release := make(chan struct{})

	c1 := New(ModuleFunc(func(b *Binder) {
		Provide[*slowA](b).In(SingletonScope()).Register(func() *slowA {
			close(entered)
			<-release
			return &slowA{}
		})
	}))

	c2 := New(ModuleFunc(func(b *Binder) {
		Provide[*fastB](b).In(SingletonScope()).Register(func() *fastB {
			return &fastB{}
		})
	}))

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := Resolve[*slowA](c1)
		assert.NoError(t, err)
	}()
	<-entered

	b, err := Resolve[*fastB](c2)
	require.NoError(t, err)
	assert.NotNil(t, b)
	assert.NotSame(t, c1.runtime.ops.waits, c2.runtime.ops.waits)

	close(release)
	wg.Wait()
}

func TestWaitGraphLeavesNoResidualEdges(t *testing.T) {
	type leaf struct{}
	type mid struct{ L *leaf }
	type top struct{ M *mid }

	entered := make(chan struct{})
	release := make(chan struct{})

	c := New(ModuleFunc(func(b *Binder) {
		Provide[*leaf](b).In(SingletonScope()).Register(func() *leaf {
			close(entered)
			<-release
			return &leaf{}
		})
		Provide[*mid](b).In(SingletonScope()).Register(func(l *leaf) *mid { return &mid{L: l} })
		Provide[*top](b).In(SingletonScope()).Register(func(m *mid) *top { return &top{M: m} })
	}))

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := Resolve[*leaf](c)
		assert.NoError(t, err)
	}()
	<-entered
	go func() {
		defer wg.Done()
		_, err := Resolve[*top](c)
		assert.NoError(t, err)
	}()

	waitForBlockedWaiters(t, c, 1)
	close(release)
	wg.Wait()

	assert.Equal(t, 0, blockedWaiters(c))
}

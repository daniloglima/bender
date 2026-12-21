package bender

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisposedChildrenAreUnregistered(t *testing.T) {
	type reqItem struct{ v int }
	root := New(ModuleFunc(func(b *Binder) {
		Provide[*reqItem](b).In(RequestScope()).Register(func() *reqItem { return &reqItem{v: 1} })
	}))

	for i := 0; i < 1000; i++ {
		s := root.CreateScope()
		_, err := Resolve[*reqItem](s)
		require.NoError(t, err)
		require.NoError(t, s.Dispose())
	}

	root.scope.lifecycle.mu.Lock()
	remaining := len(root.scope.lifecycle.children)
	root.scope.lifecycle.mu.Unlock()

	assert.Equal(t, 0, remaining)
}

func TestParentDisposeRacesWithChildDispose(t *testing.T) {
	type res struct{ disposed *atomic.Int64 }

	for iter := 0; iter < 50; iter++ {
		var count atomic.Int64
		root := New(ModuleFunc(func(b *Binder) {
			Provide[Disposable](b).In(RequestScope()).Register(func() Disposable {
				return DisposableFunc(func() error {
					count.Add(1)
					return nil
				})
			})
		}))

		const n = 16
		children := make([]*Container, n)
		for i := 0; i < n; i++ {
			children[i] = root.CreateScope()
			_, err := Resolve[Disposable](children[i])
			require.NoError(t, err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(n + 1)
		go func() {
			defer wg.Done()
			<-start
			_ = root.Dispose()
		}()
		for i := 0; i < n; i++ {
			c := children[i]
			go func() {
				defer wg.Done()
				<-start
				_ = c.Dispose()
			}()
		}
		close(start)
		wg.Wait()

		assert.Equal(t, int64(n), count.Load())
	}
}

func TestNestedScopesAreUnregistered(t *testing.T) {
	root := New()
	child := root.CreateScope()
	grand := child.CreateScope()

	require.NoError(t, grand.Dispose())

	child.scope.lifecycle.mu.Lock()
	childRemaining := len(child.scope.lifecycle.children)
	child.scope.lifecycle.mu.Unlock()
	assert.Equal(t, 0, childRemaining)

	require.NoError(t, child.Dispose())

	root.scope.lifecycle.mu.Lock()
	rootRemaining := len(root.scope.lifecycle.children)
	root.scope.lifecycle.mu.Unlock()
	assert.Equal(t, 0, rootRemaining)
}

func BenchmarkScopeCreateAndDispose(b *testing.B) {
	type reqData struct{ id int }
	root := New(ModuleFunc(func(binder *Binder) {
		Provide[*reqData](binder).In(RequestScope()).Register(func() *reqData { return &reqData{id: 1} })
	}))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := root.CreateScope()
		_, _ = Resolve[*reqData](s)
		_ = s.Dispose()
	}
}

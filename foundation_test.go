package bender

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLifetimeAndOwnershipStrings(t *testing.T) {
	assert.Equal(t, "transient", LifetimeTransient.String())
	assert.Equal(t, "request", LifetimeRequest.String())
	assert.Equal(t, "application", LifetimeApplication.String())
	assert.Equal(t, "custom", LifetimeCustom.String())
	assert.Equal(t, "unknown", Lifetime(99).String())

	assert.Equal(t, "container", ContainerOwned.String())
	assert.Equal(t, "external", ExternallyOwned.String())
	assert.Equal(t, "unknown", Ownership(99).String())
}

func TestBinderFreezePreventsMutation(t *testing.T) {
	b := NewBinder()
	Provide[int](b).Register(func() int { return 1 })
	reg := b.Freeze()

	assert.Equal(t, 1, reg.Len())
	bd, ok := reg.Lookup(keyOfType(typeOf[int](), ""))
	require.True(t, ok)
	assert.Equal(t, LifetimeTransient, bd.lifetime)
	assert.Equal(t, ContainerOwned, bd.ownership)

	require.Panics(t, func() {
		Provide[string](b).Register(func() string { return "x" })
	})
	require.Panics(t, func() {
		Instance(b, "x")
	})
	require.Panics(t, func() {
		b.Install(ModuleFunc(func(_ *Binder) {}))
	})

	assert.Equal(t, 1, reg.Len())
}

func TestRegistryMetadataCopyIsImmutable(t *testing.T) {
	b := NewBinder()
	Provide[int](b).Register(func() int { return 1 })
	Provide[string](b).In(SingletonScope()).Register(func(_ int) string { return "ok" })
	reg := b.Freeze()

	all := reg.All()
	require.Len(t, all, 2)
	all[0].dependencies = nil
	all[1].dependencies[0] = Key{}

	bd, ok := reg.Lookup(keyOfType(typeOf[string](), ""))
	require.True(t, ok)
	meta := bd.Metadata()
	require.Len(t, meta.Dependencies, 1)
	assert.Equal(t, keyOfType(typeOf[int](), ""), meta.Dependencies[0])
	meta.Dependencies[0] = Key{}

	bd2, ok := reg.Lookup(keyOfType(typeOf[string](), ""))
	require.True(t, ok)
	assert.Equal(t, keyOfType(typeOf[int](), ""), bd2.Metadata().Dependencies[0])
}

func TestRegistryConcurrentReads(t *testing.T) {
	b := NewBinder()
	Provide[int](b).Register(func() int { return 1 })
	reg := b.Freeze()
	k := keyOfType(typeOf[int](), "")

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				bd, ok := reg.Lookup(k)
				assert.True(t, ok)
				assert.Equal(t, LifetimeTransient, bd.lifetime)
				assert.Len(t, reg.All(), 1)
			}
		}()
	}
	wg.Wait()
}

type explicitOwnedDisposable struct {
	disposed atomic.Int64
}

func (d *explicitOwnedDisposable) Dispose() error {
	d.disposed.Add(1)
	return nil
}

func TestExplicitOwnershipOverridesDefault(t *testing.T) {
	ext := &explicitOwnedDisposable{}
	c1 := New(ModuleFunc(func(b *Binder) {
		Provide[*explicitOwnedDisposable](b).In(SingletonScope()).OwnedBy(ContainerOwned).Instance(ext)
	}))
	_ = MustResolve[*explicitOwnedDisposable](c1)
	require.NoError(t, c1.Dispose())
	assert.Equal(t, int64(1), ext.disposed.Load())

	internal := &explicitOwnedDisposable{}
	c2 := New(ModuleFunc(func(b *Binder) {
		Provide[*explicitOwnedDisposable](b).In(SingletonScope()).OwnedBy(ExternallyOwned).Register(func() *explicitOwnedDisposable {
			return internal
		})
	}))
	_ = MustResolve[*explicitOwnedDisposable](c2)
	require.NoError(t, c2.Dispose())
	assert.Equal(t, int64(0), internal.disposed.Load())
}

package bender

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuiltinScopeHelpersAndDetection(t *testing.T) {
	assert.True(t, isBuiltinSingleton(SingletonScope()))
	assert.True(t, isBuiltinTransient(TransientScope()))
	assert.True(t, isBuiltinRequest(RequestScope()))
}

func TestNewRequestScopeReturnsBuiltinRequestScope(t *testing.T) {
	assert.Equal(t, RequestScope(), NewRequestScope())
}

func TestBuiltinScopeMethods(t *testing.T) {
	k := keyOfType(typeOf[int](), "")

	_, ok := TransientScope().Get(k)
	assert.False(t, ok)
	TransientScope().Set(k, 1)
	assert.NotEmpty(t, TransientScope().String())

	_, ok = SingletonScope().Get(k)
	assert.False(t, ok)
	SingletonScope().Set(k, 1)
	assert.NotEmpty(t, SingletonScope().String())

	_, ok = RequestScope().Get(k)
	assert.False(t, ok)
	RequestScope().Set(k, 1)
	assert.NotEmpty(t, RequestScope().String())

	lifecycleAware, ok := RequestScope().(ContainerLifecycleScope)
	require.True(t, ok)
	assert.True(t, lifecycleAware.TrackInContainer())
}

func TestCacheScopeDirectGetOrCreateNested(t *testing.T) {
	scope := NewCacheScope("direct")
	outer := keyOfType(typeOf[string](), "")
	inner := keyOfType(typeOf[int](), "")

	done := make(chan error, 1)
	go func() {
		_, created, err := scope.GetOrCreate(outer, func() (any, error) {
			v, _, err := scope.GetOrCreate(inner, func() (any, error) { return 42, nil })
			return v, err
		})
		if err == nil && !created {
			t.Error("expected creation")
		}
		done <- err
	}()
	require.NoError(t, <-done)

	v, ok := scope.Get(inner)
	require.True(t, ok)
	assert.Equal(t, 42, v)
	assert.Equal(t, "direct", scope.String())
}

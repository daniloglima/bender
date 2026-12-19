package bender_test

import (
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nilSampleIface interface {
	Ping() string
}

type nilSampleImpl struct{}

func (n *nilSampleImpl) Ping() string { return "pong" }

func TestResolveNilInterface(t *testing.T) {
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[nilSampleIface](b).Register(func() nilSampleIface {
			return nil
		})
	}))

	v, err := bender.Resolve[nilSampleIface](c)
	require.NoError(t, err)
	assert.Nil(t, v)

	err = c.Invoke(func(dep nilSampleIface) error {
		assert.Nil(t, dep)
		return nil
	})
	require.NoError(t, err)
}

func TestInjectNilInterface(t *testing.T) {
	type Consumer struct {
		Dep nilSampleIface
	}

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[nilSampleIface](b).Register(func() nilSampleIface {
			return nil
		})
		bender.Provide[*Consumer](b).Register(func(dep nilSampleIface) *Consumer {
			return &Consumer{Dep: dep}
		})
	}))

	consumer, err := bender.Resolve[*Consumer](c)
	require.NoError(t, err)
	assert.Nil(t, consumer.Dep)
}

func TestResolveTypedNil(t *testing.T) {
	type Consumer struct {
		Impl *nilSampleImpl
	}

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*nilSampleImpl](b).Register(func() *nilSampleImpl {
			return nil
		})
		bender.Provide[*Consumer](b).Register(func(impl *nilSampleImpl) *Consumer {
			return &Consumer{Impl: impl}
		})
	}))

	impl, err := bender.Resolve[*nilSampleImpl](c)
	require.NoError(t, err)
	assert.Nil(t, impl)

	consumer, err := bender.Resolve[*Consumer](c)
	require.NoError(t, err)
	assert.Nil(t, consumer.Impl)
}

func TestNilDoesNotMeanMissingBinding(t *testing.T) {
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[nilSampleIface](b).Named("present").Register(func() nilSampleIface {
			return nil
		})
	}))

	v, err := bender.ResolveNamed[nilSampleIface](c, "present")
	require.NoError(t, err)
	assert.Nil(t, v)

	_, err = bender.ResolveNamed[nilSampleIface](c, "absent")
	var mbe bender.MissingBindingError
	require.ErrorAs(t, err, &mbe)
}

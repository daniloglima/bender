package bender_test

import (
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRejectNilProvider(t *testing.T) {
	require.Panics(t, func() {
		b := bender.NewBinder()
		bender.Provide[*Database](b).Register(nil)
	})

	require.Panics(t, func() {
		var fn func() *Database
		b := bender.NewBinder()
		bender.Provide[*Database](b).Register(fn)
	})
}

func TestRejectVariadicProvider(t *testing.T) {
	require.Panics(t, func() {
		b := bender.NewBinder()
		bender.Provide[*Database](b).Register(func(deps ...*UserRepository) *Database {
			return &Database{}
		})
	})
}

func TestRejectNilInvoke(t *testing.T) {
	c := bender.New()

	err := c.Invoke(nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "function")

	var fn func()
	err = c.Invoke(fn)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nil")
}

func TestVariadicInvokePolicy(t *testing.T) {
	c := bender.New()

	err := c.Invoke(func(args ...int) {})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "variadic")
}

func TestInvalidProviderSignature(t *testing.T) {
	cases := []any{
		42,
		func() {},
		func() (*Database, error, error) { return nil, nil, nil },
		func() (*Database, string) { return nil, "" },
		func() string { return "wrong" },
	}

	for _, fn := range cases {
		require.Panics(t, func() {
			b := bender.NewBinder()
			bender.Provide[*Database](b).Register(fn)
		})
	}
}

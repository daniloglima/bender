package bender_test

import (
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type concreteStructError struct {
	msg string
}

func (e concreteStructError) Error() string {
	return e.msg
}

type typedPtrError struct {
	msg string
}

func (e *typedPtrError) Error() string {
	return e.msg
}

func TestConcreteErrorReturn(t *testing.T) {
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*Database](b).Register(func() (*Database, concreteStructError) {
			return nil, concreteStructError{msg: "struct error"}
		})
	}))

	_, err := bender.Resolve[*Database](c)
	require.Error(t, err)
	assert.Equal(t, "struct error", err.Error())
}

func TestInvokeConcreteErrorReturn(t *testing.T) {
	c := bender.New()

	err := c.Invoke(func() concreteStructError {
		return concreteStructError{msg: "invoke struct error"}
	})
	require.Error(t, err)
	assert.Equal(t, "invoke struct error", err.Error())
}

func TestTypedNilErrorPolicy(t *testing.T) {
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*Database](b).Register(func() (*Database, *typedPtrError) {
			return &Database{ConnectionString: "ok"}, nil
		})
	}))

	db, err := bender.Resolve[*Database](c)
	require.NoError(t, err)
	assert.Equal(t, "ok", db.ConnectionString)

	err = c.Invoke(func() *typedPtrError {
		return nil
	})
	require.NoError(t, err)
}

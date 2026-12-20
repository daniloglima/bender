package bender_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type disposeStep struct {
	name  string
	err   error
	panic any
	log   *[]string
	mu    *sync.Mutex
}

func (d *disposeStep) Dispose() error {
	if d.log != nil {
		d.mu.Lock()
		*d.log = append(*d.log, d.name)
		d.mu.Unlock()
	}
	if d.panic != nil {
		panic(d.panic)
	}
	return d.err
}

func TestDisposeContinuesAfterError(t *testing.T) {
	var log []string
	var mu sync.Mutex
	errFail := errors.New("middle failed")

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*disposeStep](b).Named("1").Register(func() *disposeStep {
			return &disposeStep{name: "1", log: &log, mu: &mu}
		})
		bender.Provide[*disposeStep](b).Named("2").Register(func() *disposeStep {
			return &disposeStep{name: "2", err: errFail, log: &log, mu: &mu}
		})
		bender.Provide[*disposeStep](b).Named("3").Register(func() *disposeStep {
			return &disposeStep{name: "3", log: &log, mu: &mu}
		})
	}))

	_ = bender.MustResolveNamed[*disposeStep](c, "1")
	_ = bender.MustResolveNamed[*disposeStep](c, "2")
	_ = bender.MustResolveNamed[*disposeStep](c, "3")

	err := c.Dispose()
	require.ErrorIs(t, err, errFail)
	assert.Equal(t, []string{"3", "2", "1"}, log)
}

func TestDisposeReturnsJoinedErrors(t *testing.T) {
	errA := errors.New("err A")
	errB := errors.New("err B")

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*disposeStep](b).Named("a").Register(func() *disposeStep {
			return &disposeStep{name: "a", err: errA}
		})
		bender.Provide[*disposeStep](b).Named("b").Register(func() *disposeStep {
			return &disposeStep{name: "b", err: errB}
		})
	}))

	_ = bender.MustResolveNamed[*disposeStep](c, "a")
	_ = bender.MustResolveNamed[*disposeStep](c, "b")

	err := c.Dispose()
	require.ErrorIs(t, err, errA)
	require.ErrorIs(t, err, errB)

	err2 := c.Dispose()
	require.ErrorIs(t, err2, errA)
	require.ErrorIs(t, err2, errB)
}

func TestDisposeReverseOrder(t *testing.T) {
	var log []string
	var mu sync.Mutex

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*disposeStep](b).Named("first").Register(func() *disposeStep {
			return &disposeStep{name: "first", log: &log, mu: &mu}
		})
		bender.Provide[*disposeStep](b).Named("second").Register(func() *disposeStep {
			return &disposeStep{name: "second", log: &log, mu: &mu}
		})
		bender.Provide[*disposeStep](b).Named("third").Register(func() *disposeStep {
			return &disposeStep{name: "third", log: &log, mu: &mu}
		})
	}))

	_ = bender.MustResolveNamed[*disposeStep](c, "first")
	_ = bender.MustResolveNamed[*disposeStep](c, "second")
	_ = bender.MustResolveNamed[*disposeStep](c, "third")

	require.NoError(t, c.Dispose())
	assert.Equal(t, []string{"third", "second", "first"}, log)
}

func TestDisposeCallbackPanicPolicy(t *testing.T) {
	var log []string
	var mu sync.Mutex

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*disposeStep](b).Named("1").Register(func() *disposeStep {
			return &disposeStep{name: "1", log: &log, mu: &mu}
		})
		bender.Provide[*disposeStep](b).Named("2").Register(func() *disposeStep {
			return &disposeStep{name: "2", panic: "cleanup boom", log: &log, mu: &mu}
		})
		bender.Provide[*disposeStep](b).Named("3").Register(func() *disposeStep {
			return &disposeStep{name: "3", log: &log, mu: &mu}
		})
	}))

	_ = bender.MustResolveNamed[*disposeStep](c, "1")
	_ = bender.MustResolveNamed[*disposeStep](c, "2")
	_ = bender.MustResolveNamed[*disposeStep](c, "3")

	var err error
	require.NotPanics(t, func() {
		err = c.Dispose()
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cleanup boom")
	assert.Equal(t, []string{"3", "2", "1"}, log)
}

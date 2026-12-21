package bender_test

import (
	"sync"
	"testing"
	"time"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/require"
)

func TestDisposeFromProviderDoesNotDeadlock(t *testing.T) {
	type probe struct{}
	var root *bender.Container
	var providerErr error

	root = bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*probe](b).In(bender.SingletonScope()).Register(func(c *bender.Container) *probe {
			providerErr = c.Dispose()
			return &probe{}
		})
	}))

	done := make(chan error, 1)
	go func() {
		_, err := bender.Resolve[*probe](root)
		done <- err
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock: Dispose from provider blocked")
	}
	require.ErrorIs(t, providerErr, bender.ErrReentrantDispose)

	var childErr error
	root2 := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*probe](b).In(bender.RequestScope()).Register(func(c *bender.Container) *probe {
			childErr = c.Dispose()
			return &probe{}
		})
	}))
	child := root2.CreateScope()
	done2 := make(chan error, 1)
	go func() {
		_, err := bender.Resolve[*probe](child)
		done2 <- err
	}()
	select {
	case err := <-done2:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock: root.Dispose from child provider blocked")
	}
	require.ErrorIs(t, childErr, bender.ErrReentrantDispose)
	require.NoError(t, root2.Dispose())
}

func TestDisposeFromInvokeDoesNotDeadlock(t *testing.T) {
	c := bender.New()

	done := make(chan error, 1)
	go func() {
		done <- c.Invoke(func(sc *bender.Container) error {
			err := sc.Dispose()
			require.ErrorIs(t, err, bender.ErrReentrantDispose)
			return nil
		})
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock: Dispose from Invoke blocked")
	}
}

type reentrantDisposable struct {
	target *bender.Container
	done   chan struct{}
}

func (d *reentrantDisposable) Dispose() error {
	d.target.RequestDispose()
	close(d.done)
	return nil
}

func TestReentrantDisposableDoesNotDeadlock(t *testing.T) {
	var root *bender.Container
	var item *reentrantDisposable

	root = bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*reentrantDisposable](b).In(bender.SingletonScope()).Register(func() *reentrantDisposable {
			item = &reentrantDisposable{target: root, done: make(chan struct{})}
			return item
		})
	}))

	_ = bender.MustResolve[*reentrantDisposable](root)

	done := make(chan error, 1)
	go func() {
		done <- root.Dispose()
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("deadlock: reentrant RequestDispose from Disposable blocked")
	}
	<-item.done
}

func TestConcurrentDisposeWaitsForCompletion(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})

	type slowDisposable struct{}
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[bender.Disposable](b).In(bender.SingletonScope()).Register(func() bender.Disposable {
			return bender.DisposableFunc(func() error {
				close(entered)
				<-release
				close(finished)
				return nil
			})
		})
	}))
	_ = slowDisposable{}
	_ = bender.MustResolve[bender.Disposable](c)

	var wg sync.WaitGroup
	wg.Add(2)
	errs := make([]error, 2)

	go func() {
		defer wg.Done()
		errs[0] = c.Dispose()
	}()
	<-entered

	secondReturned := make(chan struct{})
	go func() {
		defer wg.Done()
		errs[1] = c.Dispose()
		close(secondReturned)
	}()

	select {
	case <-secondReturned:
		t.Fatal("concurrent Dispose returned before first Dispose completed")
	case <-time.After(30 * time.Millisecond):
	}

	close(release)
	wg.Wait()
	<-finished
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
}

package bender_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestDisposeFromInjectedContainer(t *testing.T) {
	type item struct{}
	var disposed atomic.Int64

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[bender.Disposable](b).In(bender.SingletonScope()).Register(func() bender.Disposable {
			return bender.DisposableFunc(func() error {
				disposed.Add(1)
				return nil
			})
		})
		bender.Provide[*item](b).Register(func(c *bender.Container) *item {
			_ = c.RequestDispose()
			return &item{}
		})
	}))

	_ = bender.MustResolve[bender.Disposable](root)
	_, err := bender.Resolve[*item](root)
	require.NoError(t, err)

	select {
	case <-root.DisposeDone():
	case <-time.After(3 * time.Second):
		t.Fatal("RequestDispose from injected container was lost")
	}

	assert.Equal(t, int64(1), disposed.Load())
	require.NoError(t, root.DisposeErr())
}

func TestConcurrentRequestDispose(t *testing.T) {
	expectedErr := errors.New("cleanup boom")
	var calls atomic.Int64

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[bender.Disposable](b).In(bender.SingletonScope()).Register(func() bender.Disposable {
			return bender.DisposableFunc(func() error {
				calls.Add(1)
				return expectedErr
			})
		})
	}))

	_ = bender.MustResolve[bender.Disposable](root)

	const workers = 16
	var wg sync.WaitGroup
	wg.Add(workers)
	dones := make([]<-chan struct{}, workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			dones[i] = root.RequestDispose()
		}()
	}
	wg.Wait()

	for _, ch := range dones {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent RequestDispose did not finish")
		}
	}

	assert.Equal(t, int64(1), calls.Load())
	require.ErrorIs(t, root.DisposeErr(), expectedErr)
	require.ErrorIs(t, root.Dispose(), expectedErr)
}

func TestRequestDisposeFromCleanup(t *testing.T) {
	var root *bender.Container
	var count atomic.Int64

	root = bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[bender.Disposable](b).In(bender.SingletonScope()).Register(func() bender.Disposable {
			return bender.DisposableFunc(func() error {
				count.Add(1)
				_ = root.RequestDispose()
				return nil
			})
		})
	}))

	_ = bender.MustResolve[bender.Disposable](root)
	require.NoError(t, root.Dispose())
	<-root.DisposeDone()
	assert.Equal(t, int64(1), count.Load())
}

func TestAsyncNestedResolveDuringShutdown(t *testing.T) {
	type leaf struct{ disposed *atomic.Int64 }
	type outer struct{}

	var disposed atomic.Int64
	asyncEntered := make(chan struct{})
	asyncRelease := make(chan struct{})
	asyncErr := make(chan error, 1)

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[bender.Disposable](b).In(bender.RequestScope()).Register(func() bender.Disposable {
			<-asyncRelease
			return bender.DisposableFunc(func() error {
				disposed.Add(1)
				return nil
			})
		})
		bender.Provide[*outer](b).Register(func(c *bender.Container) *outer {
			go func() {
				close(asyncEntered)
				_, err := bender.Resolve[bender.Disposable](c)
				asyncErr <- err
			}()
			<-asyncEntered
			time.Sleep(10 * time.Millisecond)
			return &outer{}
		})
	}))

	_, err := bender.Resolve[*outer](root)
	require.NoError(t, err)

	disposeDone := root.RequestDispose()
	select {
	case <-disposeDone:
		t.Fatal("Dispose finished while async child resolution was still active")
	case <-time.After(30 * time.Millisecond):
	}

	close(asyncRelease)
	require.NoError(t, <-asyncErr)
	select {
	case <-disposeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Dispose did not finish after async child completed")
	}
	assert.Equal(t, int64(1), disposed.Load())
	_ = leaf{}
}

func TestOperationFrameAdmissionRace(t *testing.T) {
	type probe struct{}
	var captured *bender.Container

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*probe](b).Register(func(c *bender.Container) *probe {
			captured = c
			return &probe{}
		})
	}))

	_, err := bender.Resolve[*probe](root)
	require.NoError(t, err)

	require.NoError(t, root.Dispose())
	_, err = bender.Resolve[*probe](captured)
	require.ErrorIs(t, err, bender.ErrContainerDisposed)
}

func TestAncestorShutdownAdmission(t *testing.T) {
	type reqItem struct{}
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*reqItem](b).In(bender.RequestScope()).Register(func() *reqItem { return &reqItem{} })
	}))

	child := root.CreateScope()
	grand := child.CreateScope()

	require.NoError(t, child.Dispose())

	_, err := bender.Resolve[*reqItem](grand)
	require.ErrorIs(t, err, bender.ErrContainerDisposed)

	greatGrand := grand.CreateScope()
	_, err = bender.Resolve[*reqItem](greatGrand)
	require.ErrorIs(t, err, bender.ErrContainerDisposed)
}

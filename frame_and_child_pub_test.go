package bender_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProviderFrameExpiresAfterReturn(t *testing.T) {
	type inner struct{}
	type outer struct{}

	var capturedInner *bender.Container
	var afterReturnErr error
	var innerCalls atomic.Int64
	asyncEntered := make(chan struct{})
	asyncRelease := make(chan struct{})
	asyncErr := make(chan error, 1)
	var asyncDisposed atomic.Int64

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[bender.Disposable](b).In(bender.RequestScope()).Register(func() bender.Disposable {
			close(asyncEntered)
			<-asyncRelease
			return bender.DisposableFunc(func() error {
				asyncDisposed.Add(1)
				return nil
			})
		})
		bender.Provide[*inner](b).Register(func(c *bender.Container) *inner {
			if innerCalls.Add(1) == 1 {
				capturedInner = c
				go func() {
					_, err := bender.Resolve[bender.Disposable](c)
					asyncErr <- err
				}()
				<-asyncEntered
			}
			return &inner{}
		})
		bender.Provide[*outer](b).Register(func(_ *inner) *outer {
			_, afterReturnErr = bender.Resolve[*inner](capturedInner)
			return &outer{}
		})
	}))

	_, err := bender.Resolve[*outer](root)
	require.NoError(t, err)
	require.NoError(t, afterReturnErr)
	assert.Equal(t, int64(2), innerCalls.Load())

	done := root.RequestDispose()
	select {
	case <-done:
		t.Fatal("shutdown finished before async resolution from expired inner frame completed")
	case <-time.After(30 * time.Millisecond):
	}

	close(asyncRelease)
	require.NoError(t, <-asyncErr)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not complete")
	}
	assert.Equal(t, int64(1), asyncDisposed.Load())
}

func TestChildScopeCreationDuringParentShutdown(t *testing.T) {
	type reqItem struct{}
	for iter := 0; iter < 50; iter++ {
		root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*reqItem](b).In(bender.RequestScope()).Register(func() *reqItem { return &reqItem{} })
		}))

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		var child *bender.Container
		go func() {
			defer wg.Done()
			<-start
			_ = root.Dispose()
		}()
		go func() {
			defer wg.Done()
			<-start
			child = root.CreateScope()
		}()
		close(start)
		wg.Wait()

		_, err := bender.Resolve[*reqItem](child)
		require.ErrorIs(t, err, bender.ErrContainerDisposed)
	}
}

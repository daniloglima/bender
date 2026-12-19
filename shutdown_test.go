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

type shutdownResource struct {
	name     string
	order    *[]string
	orderMu  *sync.Mutex
	disposed atomic.Int64
	delay    time.Duration
}

func (r *shutdownResource) Dispose() error {
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
	r.disposed.Add(1)
	if r.order != nil {
		r.orderMu.Lock()
		*r.order = append(*r.order, r.name)
		r.orderMu.Unlock()
	}
	return nil
}

func TestResolveAfterDispose(t *testing.T) {
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*shutdownResource](b).In(bender.SingletonScope()).Register(func() *shutdownResource {
			return &shutdownResource{name: "s"}
		})
	}))

	require.NoError(t, c.Dispose())

	_, err := bender.Resolve[*shutdownResource](c)
	require.ErrorIs(t, err, bender.ErrContainerDisposed)

	_, err = bender.ResolveNamed[*shutdownResource](c, "missing")
	require.ErrorIs(t, err, bender.ErrContainerDisposed)

	err = c.Invoke(func() {})
	require.ErrorIs(t, err, bender.ErrContainerDisposed)
}

func TestCreateScopeAfterDispose(t *testing.T) {
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*shutdownResource](b).In(bender.RequestScope()).Register(func() *shutdownResource {
			return &shutdownResource{name: "req"}
		})
	}))

	require.NoError(t, root.Dispose())

	child := root.CreateScope()
	_, err := bender.Resolve[*shutdownResource](child)
	require.ErrorIs(t, err, bender.ErrContainerDisposed)
}

func TestDisposeDuringResolution(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var res *shutdownResource
	type fastProbe struct{}

	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*shutdownResource](b).In(bender.SingletonScope()).Register(func() *shutdownResource {
			close(entered)
			<-release
			res = &shutdownResource{name: "slow"}
			return res
		})
		bender.Provide[*fastProbe](b).Register(func() *fastProbe { return &fastProbe{} })
	}))

	resolveErr := make(chan error, 1)
	go func() {
		_, err := bender.Resolve[*shutdownResource](c)
		resolveErr <- err
	}()
	<-entered

	disposeErr := make(chan error, 1)
	go func() {
		disposeErr <- c.Dispose()
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err := bender.Resolve[*fastProbe](c)
		if err != nil {
			require.ErrorIs(t, err, bender.ErrContainerDisposed)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Dispose to enter disposing state")
		}
		time.Sleep(time.Millisecond)
	}

	select {
	case err := <-disposeErr:
		t.Fatalf("Dispose returned before active resolution finished: %v", err)
	default:
	}

	close(release)
	require.NoError(t, awaitAll(t, 1, resolveErr)[0])
	require.NoError(t, awaitAll(t, 1, disposeErr)[0])
	assert.Equal(t, int64(1), res.disposed.Load())
}

func TestConcurrentDisposeWaits(t *testing.T) {
	res := &shutdownResource{name: "slow-dispose", delay: 30 * time.Millisecond}
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*shutdownResource](b).In(bender.SingletonScope()).Register(func() *shutdownResource {
			return res
		})
	}))

	_ = bender.MustResolve[*shutdownResource](c)

	const workers = 8
	start := make(chan struct{})
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			<-start
			err := c.Dispose()
			if err == nil && res.disposed.Load() != 1 {
				t.Errorf("Dispose returned before resource was disposed (count=%d)", res.disposed.Load())
			}
			errs <- err
		}()
	}
	close(start)

	for _, err := range awaitAll(t, workers, errs) {
		require.NoError(t, err)
	}
	assert.Equal(t, int64(1), res.disposed.Load())
}

func TestRootShutdownWithChildren(t *testing.T) {
	var order []string
	var orderMu sync.Mutex

	type rootRes struct{ *shutdownResource }
	type childRes struct{ *shutdownResource }

	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*rootRes](b).In(bender.SingletonScope()).Register(func() *rootRes {
			return &rootRes{&shutdownResource{name: "root", order: &order, orderMu: &orderMu}}
		})
		bender.Provide[*childRes](b).In(bender.RequestScope()).Register(func() *childRes {
			return &childRes{&shutdownResource{name: "child", order: &order, orderMu: &orderMu}}
		})
	}))

	r := bender.MustResolve[*rootRes](root)
	child1 := root.CreateScope()
	c1 := bender.MustResolve[*childRes](child1)
	child2 := root.CreateScope()
	c2 := bender.MustResolve[*childRes](child2)

	require.NoError(t, root.Dispose())

	assert.Equal(t, int64(1), r.disposed.Load())
	assert.Equal(t, int64(1), c1.disposed.Load())
	assert.Equal(t, int64(1), c2.disposed.Load())
	require.Len(t, order, 3)
	assert.Equal(t, "root", order[2])
}

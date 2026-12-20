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

const deadlockDeadline = 5 * time.Second

type cycGateA struct{}
type cycGateB struct{}
type cycSA struct{}
type cycSB struct{}

func awaitAll(t *testing.T, n int, errs <-chan error) []error {
	t.Helper()
	out := make([]error, 0, n)
	for i := 0; i < n; i++ {
		select {
		case err := <-errs:
			out = append(out, err)
		case <-time.After(deadlockDeadline):
			t.Fatalf("deadlock: %d/%d resolutions finished", i, n)
		}
	}
	return out
}

func TestSingletonConcurrentCycle(t *testing.T) {
	var barrier sync.WaitGroup
	barrier.Add(2)
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*cycGateA](b).Register(func() *cycGateA {
			barrier.Done()
			barrier.Wait()
			return &cycGateA{}
		})
		bender.Provide[*cycGateB](b).Register(func() *cycGateB {
			barrier.Done()
			barrier.Wait()
			return &cycGateB{}
		})
		bender.Provide[*cycSA](b).In(bender.SingletonScope()).Register(func(_ *cycGateA, _ *cycSB) *cycSA { return &cycSA{} })
		bender.Provide[*cycSB](b).In(bender.SingletonScope()).Register(func(_ *cycGateB, _ *cycSA) *cycSB { return &cycSB{} })
	}))

	errs := make(chan error, 2)
	go func() { _, err := bender.Resolve[*cycSA](c); errs <- err }()
	go func() { _, err := bender.Resolve[*cycSB](c); errs <- err }()

	for _, err := range awaitAll(t, 2, errs) {
		var ce bender.CycleError
		require.ErrorAs(t, err, &ce)
		assert.GreaterOrEqual(t, len(ce.Cycle), 3)
	}
}

type indepA struct{}
type indepB struct{}

func TestIndependentSingletonsInitializeConcurrently(t *testing.T) {
	var barrier sync.WaitGroup
	barrier.Add(2)
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*indepA](b).In(bender.SingletonScope()).Register(func() *indepA {
			barrier.Done()
			barrier.Wait()
			return &indepA{}
		})
		bender.Provide[*indepB](b).In(bender.SingletonScope()).Register(func() *indepB {
			barrier.Done()
			barrier.Wait()
			return &indepB{}
		})
	}))

	errs := make(chan error, 2)
	go func() { _, err := bender.Resolve[*indepA](c); errs <- err }()
	go func() { _, err := bender.Resolve[*indepB](c); errs <- err }()

	for _, err := range awaitAll(t, 2, errs) {
		require.NoError(t, err)
	}
}

type diamondA struct {
	B *diamondB
	C *diamondC
}
type diamondB struct{ D *diamondD }
type diamondC struct{ D *diamondD }
type diamondD struct{}

func TestConcurrentAcyclicGraph(t *testing.T) {
	var builds [4]atomic.Int64
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*diamondA](b).In(bender.SingletonScope()).Register(func(b *diamondB, c *diamondC) *diamondA {
			builds[0].Add(1)
			return &diamondA{B: b, C: c}
		})
		bender.Provide[*diamondB](b).In(bender.SingletonScope()).Register(func(d *diamondD) *diamondB {
			builds[1].Add(1)
			return &diamondB{D: d}
		})
		bender.Provide[*diamondC](b).In(bender.SingletonScope()).Register(func(d *diamondD) *diamondC {
			builds[2].Add(1)
			return &diamondC{D: d}
		})
		bender.Provide[*diamondD](b).In(bender.SingletonScope()).Register(func() *diamondD {
			builds[3].Add(1)
			return &diamondD{}
		})
	}))

	const workers = 64
	start := make(chan struct{})
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			<-start
			var err error
			switch i % 4 {
			case 0:
				_, err = bender.Resolve[*diamondA](c)
			case 1:
				_, err = bender.Resolve[*diamondB](c)
			case 2:
				_, err = bender.Resolve[*diamondC](c)
			default:
				_, err = bender.Resolve[*diamondD](c)
			}
			errs <- err
		}()
	}
	close(start)

	for _, err := range awaitAll(t, workers, errs) {
		require.NoError(t, err)
	}
	for i := range builds {
		assert.Equal(t, int64(1), builds[i].Load())
	}
	a := bender.MustResolve[*diamondA](c)
	assert.Same(t, a.B.D, a.C.D)
}

type dynSelf struct{}

func TestDynamicCycleWithinResolution(t *testing.T) {
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*dynSelf](b).In(bender.SingletonScope()).Register(func(c *bender.Container) (*dynSelf, error) {
			if _, err := bender.Resolve[*dynSelf](c); err != nil {
				return nil, err
			}
			return &dynSelf{}, nil
		})
	}))

	errs := make(chan error, 1)
	go func() { _, err := bender.Resolve[*dynSelf](c); errs <- err }()

	err := awaitAll(t, 1, errs)[0]
	var ce bender.CycleError
	require.ErrorAs(t, err, &ce)
}

type dynLater struct{ c *bender.Container }

func TestCapturedContainerAfterResolutionStartsFreshOperation(t *testing.T) {
	c := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*dynLater](b).In(bender.SingletonScope()).Register(func(c *bender.Container) *dynLater {
			return &dynLater{c: c}
		})
	}))

	first := bender.MustResolve[*dynLater](c)

	errs := make(chan error, 1)
	var second *dynLater
	go func() {
		var err error
		second, err = bender.Resolve[*dynLater](first.c)
		errs <- err
	}()

	require.NoError(t, awaitAll(t, 1, errs)[0])
	assert.Same(t, first, second)
}

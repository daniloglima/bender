package bender

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"sort"
	"sync"
)

// Disposable represents an object that needs cleanup.
type Disposable interface {
	Dispose() error
}

// DisposableFunc is a function adapter for Disposable.
type DisposableFunc func() error

func (f DisposableFunc) Dispose() error {
	return f()
}

const (
	lifecycleActive = iota
	lifecycleDisposing
	lifecycleDisposed
)

// lifecycleManager manages disposable instances.
type lifecycleManager struct {
	mu                sync.Mutex
	cond              *sync.Cond
	state             int
	activeOps         int
	disposables       []Disposable
	seen              map[any]struct{}
	seenScopes        map[any]struct{}
	children          map[*lifecycleManager]uint64
	childSeq          uint64
	parent            *lifecycleManager
	disposedResources bool
	disposeDone       chan struct{}
	disposeErr        error
	ownerGoids        map[uint64]int
}

func newLifecycleManager() *lifecycleManager {
	lm := &lifecycleManager{
		disposables: make([]Disposable, 0),
		seen:        make(map[any]struct{}),
		seenScopes:  make(map[any]struct{}),
		children:    make(map[*lifecycleManager]uint64),
		ownerGoids:  make(map[uint64]int),
	}
	lm.cond = sync.NewCond(&lm.mu)
	return lm
}

func newDisposedLifecycleManager() *lifecycleManager {
	lm := newLifecycleManager()
	lm.state = lifecycleDisposed
	lm.disposedResources = true
	return lm
}

func (lm *lifecycleManager) admit() bool {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	if lm.state != lifecycleActive {
		return false
	}
	lm.activeOps++
	return true
}

func (lm *lifecycleManager) release() {
	lm.mu.Lock()
	lm.activeOps--
	if lm.state != lifecycleActive && lm.activeOps == 0 {
		lm.cond.Broadcast()
	}
	lm.mu.Unlock()
}

func (lm *lifecycleManager) addChild(child *lifecycleManager) bool {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	if lm.state != lifecycleActive {
		return false
	}
	if lm.children == nil {
		lm.children = make(map[*lifecycleManager]uint64)
	}
	lm.childSeq++
	lm.children[child] = lm.childSeq
	child.parent = lm
	return true
}

func (lm *lifecycleManager) removeChild(child *lifecycleManager) {
	if lm == nil {
		return
	}
	lm.mu.Lock()
	delete(lm.children, child)
	lm.mu.Unlock()
}

func (lm *lifecycleManager) trackScope(ds DisposableScope) {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	if lm.disposedResources {
		return
	}
	if rt := reflect.TypeOf(ds); rt != nil && rt.Comparable() {
		if _, exists := lm.seenScopes[ds]; exists {
			return
		}
		lm.seenScopes[ds] = struct{}{}
	}
	lm.disposables = append(lm.disposables, DisposableFunc(ds.Close))
}
func (lm *lifecycleManager) track(instance any) {
	if d, ok := instance.(Disposable); ok {
		lm.mu.Lock()
		defer lm.mu.Unlock()
		if lm.disposedResources {
			return
		}
		if rt := reflect.TypeOf(d); rt != nil && rt.Comparable() {
			if _, exists := lm.seen[d]; exists {
				return
			}
			lm.seen[d] = struct{}{}
		}
		lm.disposables = append(lm.disposables, d)
	}
}

func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	const prefix = "goroutine "
	if n <= len(prefix) {
		return 0
	}
	var id uint64
	for i := len(prefix); i < n; i++ {
		b := buf[i]
		if b < '0' || b > '9' {
			break
		}
		id = id*10 + uint64(b-'0')
	}
	return id
}

func (lm *lifecycleManager) enterCallback() func() {
	if lm == nil {
		return func() {}
	}
	goid := currentGoroutineID()
	lm.mu.Lock()
	if lm.ownerGoids == nil {
		lm.ownerGoids = make(map[uint64]int)
	}
	lm.ownerGoids[goid]++
	lm.mu.Unlock()
	return func() {
		lm.mu.Lock()
		if lm.ownerGoids[goid] <= 1 {
			delete(lm.ownerGoids, goid)
		} else {
			lm.ownerGoids[goid]--
		}
		lm.mu.Unlock()
	}
}

func (lm *lifecycleManager) dispose() error {
	lm.mu.Lock()
	if lm.state == lifecycleDisposed {
		err := lm.disposeErr
		lm.mu.Unlock()
		return err
	}
	if lm.activeOps > 0 || lm.state == lifecycleDisposing {
		goid := currentGoroutineID()
		if lm.ownerGoids[goid] > 0 {
			lm.mu.Unlock()
			return ErrReentrantDispose
		}
	}
	if lm.state == lifecycleDisposing {
		done := lm.disposeDone
		lm.mu.Unlock()
		<-done
		return lm.disposeErr
	}
	goid := currentGoroutineID()
	if lm.ownerGoids == nil {
		lm.ownerGoids = make(map[uint64]int)
	}
	lm.ownerGoids[goid]++
	lm.state = lifecycleDisposing
	lm.disposeDone = make(chan struct{})
	for lm.activeOps > 0 {
		lm.cond.Wait()
	}
	type childEntry struct {
		lm  *lifecycleManager
		seq uint64
	}
	children := make([]childEntry, 0, len(lm.children))
	for ch, seq := range lm.children {
		children = append(children, childEntry{lm: ch, seq: seq})
	}
	lm.children = nil
	parent := lm.parent
	lm.parent = nil
	lm.mu.Unlock()

	sort.Slice(children, func(i, j int) bool {
		return children[i].seq < children[j].seq
	})

	defer func() {
		lm.mu.Lock()
		if lm.ownerGoids[goid] <= 1 {
			delete(lm.ownerGoids, goid)
		} else {
			lm.ownerGoids[goid]--
		}
		lm.mu.Unlock()
	}()

	var errs []error
	for i := len(children) - 1; i >= 0; i-- {
		if err := children[i].lm.dispose(); err != nil {
			errs = append(errs, err)
		}
	}

	lm.mu.Lock()
	lm.disposedResources = true
	disposables := append([]Disposable(nil), lm.disposables...)
	lm.disposables = nil
	lm.seen = nil
	lm.seenScopes = nil
	lm.mu.Unlock()

	for i := len(disposables) - 1; i >= 0; i-- {
		if err := safeDispose(disposables[i]); err != nil {
			errs = append(errs, err)
		}
	}

	err := errors.Join(errs...)
	lm.mu.Lock()
	lm.disposeErr = err
	lm.state = lifecycleDisposed
	close(lm.disposeDone)
	lm.mu.Unlock()

	if parent != nil {
		parent.removeChild(lm)
	}

	return err
}

func safeDispose(d Disposable) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if rErr, ok := r.(error); ok {
				err = fmt.Errorf("bender: dispose panicked: %w", rErr)
			} else {
				err = fmt.Errorf("bender: dispose panicked: %v", r)
			}
		}
	}()
	return d.Dispose()
}

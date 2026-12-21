package bender

import (
	"errors"
	"fmt"
	"reflect"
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

var closedDoneChan = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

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
	onClose           func()
}

func newLifecycleManager() *lifecycleManager {
	lm := &lifecycleManager{
		disposables: make([]Disposable, 0),
		seen:        make(map[any]struct{}),
		seenScopes:  make(map[any]struct{}),
		children:    make(map[*lifecycleManager]uint64),
		disposeDone: make(chan struct{}),
	}
	lm.cond = sync.NewCond(&lm.mu)
	return lm
}

func newDisposedLifecycleManager() *lifecycleManager {
	lm := newLifecycleManager()
	lm.state = lifecycleDisposed
	lm.disposedResources = true
	lm.disposeDone = closedDoneChan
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

func isComparableValue(v any) bool {
	rv := reflect.ValueOf(v)
	return rv.IsValid() && rv.Comparable()
}

func (lm *lifecycleManager) trackScope(ds DisposableScope) {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	if lm.disposedResources {
		return
	}
	if isComparableValue(ds) {
		if _, exists := lm.seenScopes[ds]; exists {
			return
		}
		lm.seenScopes[ds] = struct{}{}
	}
	lm.disposables = append(lm.disposables, DisposableFunc(ds.Close))
}

func (lm *lifecycleManager) track(instance any) bool {
	if d, ok := instance.(Disposable); ok {
		lm.mu.Lock()
		defer lm.mu.Unlock()
		if lm.disposedResources {
			return false
		}
		if isComparableValue(d) {
			if _, exists := lm.seen[d]; exists {
				return true
			}
			lm.seen[d] = struct{}{}
		}
		lm.disposables = append(lm.disposables, d)
	}
	return true
}

func (lm *lifecycleManager) setOnClose(fn func()) {
	if lm == nil {
		return
	}
	lm.mu.Lock()
	lm.onClose = fn
	lm.mu.Unlock()
}

func (lm *lifecycleManager) done() <-chan struct{} {
	if lm == nil {
		return closedDoneChan
	}
	lm.mu.Lock()
	ch := lm.disposeDone
	lm.mu.Unlock()
	if ch == nil {
		return closedDoneChan
	}
	return ch
}

func (lm *lifecycleManager) err() error {
	if lm == nil {
		return nil
	}
	lm.mu.Lock()
	defer lm.mu.Unlock()
	return lm.disposeErr
}

func (lm *lifecycleManager) requestDispose() <-chan struct{} {
	if lm == nil {
		return closedDoneChan
	}
	lm.mu.Lock()
	done := lm.disposeDone
	if lm.state != lifecycleActive {
		lm.mu.Unlock()
		return done
	}
	lm.state = lifecycleDisposing
	lm.mu.Unlock()
	go lm.runDispose()
	return done
}

func (lm *lifecycleManager) dispose() error {
	if lm == nil {
		return nil
	}
	done := lm.requestDispose()
	<-done
	return lm.err()
}

func (lm *lifecycleManager) runDispose() {
	lm.mu.Lock()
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
	onClose := lm.onClose
	lm.onClose = nil
	lm.mu.Unlock()
	if onClose != nil {
		onClose()
	}

	lm.mu.Lock()
	lm.disposeErr = err
	lm.state = lifecycleDisposed
	close(lm.disposeDone)
	lm.mu.Unlock()

	if parent != nil {
		parent.removeChild(lm)
	}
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

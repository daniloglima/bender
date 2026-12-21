package bender

import (
	"errors"
	"sync"
)

type initCall struct {
	key  Key
	op   operation
	done chan struct{}
	val  any
	err  error
}

type instanceCache struct {
	mu       sync.Mutex
	values   map[Key]any
	inflight map[Key]*initCall
	closed   bool
}

func newInstanceCache() *instanceCache {
	return &instanceCache{
		values:   make(map[Key]any),
		inflight: make(map[Key]*initCall),
	}
}

func (ic *instanceCache) get(k Key) (any, bool) {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	if ic.closed {
		return nil, false
	}
	v, ok := ic.values[k]
	return v, ok
}

func (ic *instanceCache) set(k Key, v any) {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	if ic.closed {
		return
	}
	ic.values[k] = v
}

func (ic *instanceCache) evict(k Key) {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	delete(ic.values, k)
}

func (ic *instanceCache) close() {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	ic.closed = true
	ic.values = nil
}

func (ic *instanceCache) getOrCreate(k Key, st *resolveState, create func() (any, error)) (any, bool, error) {
	return ic.getOrCreateWithCommit(k, st, create, nil, nil)
}

func (ic *instanceCache) getOrCreateWithCommit(k Key, st *resolveState, create func() (any, error), onCommit func(any) bool, rollback func(any) error) (any, bool, error) {
	var wg *waitGraph
	var op operation
	if st != nil {
		wg = st.waits
		op = st.op
	}
	ic.mu.Lock()
	if ic.closed {
		ic.mu.Unlock()
		return nil, false, ErrScopeDisposed
	}
	if v, ok := ic.values[k]; ok {
		ic.mu.Unlock()
		return v, false, nil
	}
	if call, ok := ic.inflight[k]; ok {
		if err := wg.enter(st, call); err != nil {
			ic.mu.Unlock()
			return nil, false, err
		}
		ic.mu.Unlock()
		<-call.done
		wg.leave(st, call)
		return call.val, false, call.err
	}
	call := &initCall{key: k, op: op, done: make(chan struct{})}
	ic.inflight[k] = call
	ic.mu.Unlock()

	finished := false
	defer func() {
		if !finished {
			ic.mu.Lock()
			delete(ic.inflight, call.key)
			call.val = nil
			call.err = ProviderPanicError{Key: k}
			close(call.done)
			ic.mu.Unlock()
		}
	}()

	v, err := create()
	finished = true

	if err != nil {
		ic.mu.Lock()
		delete(ic.inflight, call.key)
		call.val = nil
		call.err = err
		close(call.done)
		ic.mu.Unlock()
		return nil, false, err
	}

	var pubErr error
	ic.mu.Lock()
	delete(ic.inflight, call.key)
	if ic.closed {
		pubErr = ErrScopeDisposed
	} else if onCommit != nil && !onCommit(v) {
		pubErr = ErrContainerDisposed
	} else {
		ic.values[call.key] = v
		call.val = v
		call.err = nil
		close(call.done)
		ic.mu.Unlock()
		return v, true, nil
	}
	ic.mu.Unlock()

	if v != nil && rollback != nil {
		if rbErr := rollback(v); rbErr != nil {
			pubErr = errors.Join(pubErr, rbErr)
		}
	}
	call.val = nil
	call.err = pubErr
	close(call.done)
	return nil, false, pubErr
}

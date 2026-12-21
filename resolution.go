package bender

import "sync"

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
	return ic.getOrCreateWithRollback(k, st, create, nil)
}

func (ic *instanceCache) getOrCreateWithRollback(k Key, st *resolveState, create func() (any, error), rollback func(any)) (any, bool, error) {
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
			ic.finish(call, nil, ProviderPanicError{Key: k})
		}
	}()
	v, err := create()
	finished = true
	pubVal, pubErr := ic.finish(call, v, err)
	if pubErr != nil && err == nil && v != nil && rollback != nil {
		rollback(v)
	}
	return pubVal, pubErr == nil, pubErr
}

func (ic *instanceCache) finish(call *initCall, v any, err error) (any, error) {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	delete(ic.inflight, call.key)
	if ic.closed {
		v = nil
		err = ErrScopeDisposed
	} else if err == nil {
		ic.values[call.key] = v
	} else {
		v = nil
	}
	call.val = v
	call.err = err
	close(call.done)
	return v, err
}

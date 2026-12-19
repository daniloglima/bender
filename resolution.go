package bender

import (
	"sync"
	"sync/atomic"
)

type operation uint64

var nextOpID atomic.Uint64

func newOperation() operation {
	return operation(nextOpID.Add(1))
}

type frame struct {
	active atomic.Bool
}

type opLink struct {
	op             operation
	stack          []Key
	frame          *frame
	singletonDepth int
}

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
	if st == nil {
		st = &resolveState{op: newOperation()}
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
		if err := waits.enter(st, call); err != nil {
			ic.mu.Unlock()
			return nil, false, err
		}
		ic.mu.Unlock()
		<-call.done
		waits.leave(st, call)
		return call.val, false, call.err
	}
	call := &initCall{key: k, op: st.op, done: make(chan struct{})}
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
	v, err = ic.finish(call, v, err)
	return v, err == nil, err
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

type waitGraph struct {
	mu    sync.Mutex
	edges map[operation][]*initCall
}

var waits = &waitGraph{edges: make(map[operation][]*initCall)}

func isCallDone(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (g *waitGraph) enter(st *resolveState, call *initCall) error {
	if isCallDone(call.done) {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if chain := g.path(call, st.op, make(map[operation]bool)); chain != nil {
		return CycleError{Cycle: cyclePath(st.stack, chain)}
	}
	g.edges[st.op] = append(g.edges[st.op], call)
	return nil
}

func (g *waitGraph) leave(st *resolveState, call *initCall) {
	g.mu.Lock()
	defer g.mu.Unlock()
	edges := g.edges[st.op]
	for i, c := range edges {
		if c == call {
			edges = append(edges[:i], edges[i+1:]...)
			break
		}
	}
	if len(edges) == 0 {
		delete(g.edges, st.op)
		return
	}
	g.edges[st.op] = edges
}

func (g *waitGraph) path(call *initCall, target operation, visited map[operation]bool) []*initCall {
	if isCallDone(call.done) {
		return nil
	}
	if call.op == target {
		return []*initCall{call}
	}
	if visited[call.op] {
		return nil
	}
	visited[call.op] = true
	for _, next := range g.edges[call.op] {
		if p := g.path(next, target, visited); p != nil {
			return append([]*initCall{call}, p...)
		}
	}
	return nil
}

func cyclePath(stack []Key, chain []*initCall) []Key {
	owned := chain[len(chain)-1].key
	start := 0
	if len(stack) > 0 {
		for i := len(stack) - 2; i >= 0; i-- {
			if stack[i] == owned {
				start = i
				break
			}
		}
	}
	out := append([]Key{}, stack[start:]...)
	for _, c := range chain[1:] {
		out = append(out, c.key)
	}
	return out
}

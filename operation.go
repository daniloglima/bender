package bender

import (
	"sync"
	"sync/atomic"
)

type operation uint64

type frame struct {
	mu            sync.Mutex
	active        bool
	leases        int
	parentRelease func()
}

func newFrame(parentRelease func()) *frame {
	return &frame{
		active:        true,
		leases:        1,
		parentRelease: parentRelease,
	}
}

func (f *frame) acquire() (func(), bool) {
	if f == nil {
		return nil, false
	}
	f.mu.Lock()
	if !f.active {
		f.mu.Unlock()
		return nil, false
	}
	f.leases++
	f.mu.Unlock()
	return f.release, true
}

func (f *frame) isActive() bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	active := f.active
	f.mu.Unlock()
	return active
}

func (f *frame) release() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.leases--
	done := f.leases == 0
	fn := f.parentRelease
	if done {
		f.parentRelease = nil
	}
	f.mu.Unlock()
	if done && fn != nil {
		fn()
	}
}

func (f *frame) expire() {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.active = false
	f.mu.Unlock()
	f.release()
}

type captureFrame struct {
	desc      LifetimeDescriptor
	partition string
	hasPart   bool
}

type opLink struct {
	op             operation
	stack          []Key
	frame          *frame
	singletonDepth int
	customDepth    int
	captures       []captureFrame
}

type resolveState struct {
	op             operation
	stack          []Key
	seen           map[Key]bool
	providerDepth  int
	singletonDepth int
	customDepth    int
	captures       []captureFrame
	frame          *frame
	rootFrame      *frame
	waits          *waitGraph
}

func (st *resolveState) pushCapture(desc LifetimeDescriptor, partition string, hasPart bool) func() {
	st.captures = append(st.captures, captureFrame{
		desc:      desc,
		partition: partition,
		hasPart:   hasPart,
	})
	return func() {
		st.captures = st.captures[:len(st.captures)-1]
	}
}

func (st *resolveState) enterProvider() func() {
	if st == nil {
		return func() {}
	}
	prev := st.frame
	var childFrame *frame
	if st.rootFrame != nil {
		if rel, ok := st.rootFrame.acquire(); ok {
			childFrame = newFrame(rel)
		}
	}
	st.frame = childFrame
	st.providerDepth++
	return func() {
		if childFrame != nil {
			childFrame.expire()
		}
		st.frame = prev
		st.providerDepth--
	}
}

type operationManager struct {
	waits    *waitGraph
	nextOpID atomic.Uint64
}

func newOperationManager() *operationManager {
	return &operationManager{
		waits: newWaitGraph(),
	}
}

func (om *operationManager) newOperation() operation {
	return operation(om.nextOpID.Add(1))
}

func (om *operationManager) begin(c *Container) (func(), *resolveState, bool) {
	if c.link != nil && c.link.frame != nil {
		if rel, ok := c.link.frame.acquire(); ok {
				st := &resolveState{
				op:             c.link.op,
				singletonDepth: c.link.singletonDepth,
				customDepth:    c.link.customDepth,
				captures:       append([]captureFrame(nil), c.link.captures...),
				stack:          append([]Key(nil), c.link.stack...),
				seen:           make(map[Key]bool, len(c.link.stack)),
				rootFrame:      c.link.frame,
				waits:          om.waits,
			}
			for _, k := range st.stack {
				st.seen[k] = true
			}
			return rel, st, true
		}
	}

	rel, ok := admitChain(c.scope)
	if !ok {
		return nil, nil, false
	}
	rf := newFrame(rel)
	st := &resolveState{
		op:        om.newOperation(),
		seen:      make(map[Key]bool),
		rootFrame: rf,
		waits:     om.waits,
	}
	return rf.expire, st, true
}

func admitChain(ctx *ScopeContext) (func(), bool) {
	if ctx == nil || ctx.lifecycle == nil {
		return nil, false
	}
	var chain []*lifecycleManager
	for cur := ctx; cur != nil; cur = cur.parent {
		if cur.lifecycle == nil || !cur.lifecycle.admit() {
			for i := len(chain) - 1; i >= 0; i-- {
				chain[i].release()
			}
			return nil, false
		}
		chain = append(chain, cur.lifecycle)
	}
	return func() {
		for i := len(chain) - 1; i >= 0; i-- {
			chain[i].release()
		}
	}, true
}

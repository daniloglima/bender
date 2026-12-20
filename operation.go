package bender

import "sync/atomic"

type operation uint64

type frame struct {
	active atomic.Bool
}

type opLink struct {
	op             operation
	stack          []Key
	frame          *frame
	singletonDepth int
}

type resolveState struct {
	op             operation
	stack          []Key
	seen           map[Key]bool
	providerDepth  int
	singletonDepth int
	frame          *frame
	waits          *waitGraph
}

func (st *resolveState) enterProvider() func() {
	if st == nil {
		return func() {}
	}
	prev := st.frame
	st.frame = nil
	st.providerDepth++
	return func() {
		if st.frame != nil {
			st.frame.active.Store(false)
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

func (om *operationManager) newState(link *opLink) *resolveState {
	st := &resolveState{
		seen:  make(map[Key]bool),
		waits: om.waits,
	}
	if link != nil && link.frame.active.Load() {
		st.op = link.op
		st.singletonDepth = link.singletonDepth
		st.stack = append([]Key(nil), link.stack...)
		for _, k := range st.stack {
			st.seen[k] = true
		}
		return st
	}
	st.op = om.newOperation()
	return st
}

func (om *operationManager) admit(c *Container) (func(), bool) {
	if c.link != nil && c.link.frame.active.Load() {
		return func() {}, true
	}
	if c.lifecycle == nil {
		return nil, false
	}
	if c.root != nil && c.root != c.self {
		if c.root.lifecycle == nil || !c.root.lifecycle.admit() {
			return nil, false
		}
		if !c.lifecycle.admit() {
			c.root.lifecycle.release()
			return nil, false
		}
		return func() {
			c.lifecycle.release()
			c.root.lifecycle.release()
		}, true
	}
	if !c.lifecycle.admit() {
		return nil, false
	}
	return c.lifecycle.release, true
}

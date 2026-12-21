package bender

import "sync"

type waitGraph struct {
	mu    sync.Mutex
	edges map[operation][]*initCall
}

func newWaitGraph() *waitGraph {
	return &waitGraph{
		edges: make(map[operation][]*initCall),
	}
}

func isCallDone(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (g *waitGraph) enter(st *resolveState, call *initCall) error {
	if g == nil || isCallDone(call.done) {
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
	if g == nil {
		return
	}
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

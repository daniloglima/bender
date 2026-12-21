package bender

import "sync"

type ScopeContext struct {
	id        uint64
	root      *ScopeContext
	parent    *ScopeContext
	scoped    *instanceCache
	lifecycle *lifecycleManager
	mu        sync.Mutex
	policies  map[policyPartition]*instanceCache
}

func newRootScopeContext() *ScopeContext {
	sc := &ScopeContext{
		id:        1,
		scoped:    newInstanceCache(),
		lifecycle: newLifecycleManager(),
		policies:  make(map[policyPartition]*instanceCache),
	}
	sc.root = sc
	sc.lifecycle.setOnClose(sc.closeCaches)
	return sc
}

func newChildScopeContext(id uint64, parent *ScopeContext, childLM *lifecycleManager) *ScopeContext {
	sc := &ScopeContext{
		id:        id,
		root:      parent.root,
		parent:    parent,
		scoped:    newInstanceCache(),
		lifecycle: childLM,
		policies:  make(map[policyPartition]*instanceCache),
	}
	sc.lifecycle.setOnClose(sc.closeCaches)
	return sc
}

func (sc *ScopeContext) ID() uint64 {
	if sc == nil {
		return 0
	}
	return sc.id
}

func (sc *ScopeContext) IsRoot() bool {
	return sc != nil && sc.parent == nil
}

func (sc *ScopeContext) closeCaches() {
	if sc == nil {
		return
	}
	if sc.scoped != nil {
		sc.scoped.close()
	}
	sc.mu.Lock()
	caches := make([]*instanceCache, 0, len(sc.policies))
	for _, ic := range sc.policies {
		caches = append(caches, ic)
	}
	sc.policies = nil
	sc.mu.Unlock()
	for _, ic := range caches {
		ic.close()
	}
}

func (sc *ScopeContext) policyCache(partition policyPartition) (*instanceCache, bool) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.policies == nil {
		return nil, false
	}
	ic, ok := sc.policies[partition]
	if !ok {
		ic = newInstanceCache()
		sc.policies[partition] = ic
	}
	return ic, true
}

package bender

import (
	"reflect"
	"sync"
	"sync/atomic"
)

type scopeManager struct {
	root         *ScopeContext
	singletons   *instanceCache
	logger       Logger
	nextID       atomic.Uint64
	legacyMu     sync.Mutex
	legacyCaches map[any]*instanceCache
}

func newScopeManager(logger Logger) *scopeManager {
	root := newRootScopeContext()
	singletons := newInstanceCache()
	sm := &scopeManager{
		root:         root,
		singletons:   singletons,
		logger:       logger,
		legacyCaches: make(map[any]*instanceCache),
	}
	root.lifecycle.setOnClose(func() {
		root.closeCaches()
		singletons.close()
		sm.closeLegacyCaches()
	})
	sm.nextID.Store(1)
	return sm
}

func (sm *scopeManager) closeLegacyCaches() {
	sm.legacyMu.Lock()
	caches := make([]*instanceCache, 0, len(sm.legacyCaches))
	for _, ic := range sm.legacyCaches {
		caches = append(caches, ic)
	}
	sm.legacyCaches = nil
	sm.legacyMu.Unlock()
	for _, ic := range caches {
		ic.close()
	}
}

func (sm *scopeManager) createChild(parent *ScopeContext) *ScopeContext {
	childLM := newLifecycleManager()
	sc := newChildScopeContext(sm.nextID.Add(1), parent, childLM)
	rel, ok := admitChain(parent)
	if !ok {
		sc.closeCaches()
		sc.lifecycle = newDisposedLifecycleManager()
		return sc
	}
	if !parent.lifecycle.addChild(childLM) {
		rel()
		sc.closeCaches()
		sc.lifecycle = newDisposedLifecycleManager()
		return sc
	}
	rel()
	return sc
}

func (sm *scopeManager) dispose(ctx *ScopeContext) error {
	if ctx == nil || ctx.lifecycle == nil {
		return nil
	}
	sm.logger.Debug("Container.Dispose: Disposing scoped instances")
	return ctx.lifecycle.dispose()
}

func (sm *scopeManager) requestDispose(ctx *ScopeContext) <-chan struct{} {
	if ctx == nil || ctx.lifecycle == nil {
		return closedDoneChan
	}
	return ctx.lifecycle.requestDispose()
}

func (sm *scopeManager) disposeDone(ctx *ScopeContext) <-chan struct{} {
	if ctx == nil || ctx.lifecycle == nil {
		return closedDoneChan
	}
	return ctx.lifecycle.done()
}

func (sm *scopeManager) disposeErr(ctx *ScopeContext) error {
	if ctx == nil || ctx.lifecycle == nil {
		return nil
	}
	return ctx.lifecycle.err()
}

func (sm *scopeManager) getOrCreateSingleton(b Binding, st *resolveState, create func() (any, error)) (any, error) {
	rollback := func(val any) error {
		return disposeOwnedValue(b.ownership, val)
	}
	onCommit := func(val any) bool {
		if b.ownership == ContainerOwned {
			return sm.root.lifecycle.track(val)
		}
		return true
	}
	v, created, err := sm.singletons.getOrCreateWithCommit(b.key, st, func() (any, error) {
		sm.logger.Info("Container.getOrCreateSingleton: Creating new singleton for %s", formatKey(b.key))
		return create()
	}, onCommit, rollback)
	if err != nil {
		sm.logger.Error("Container.getOrCreateSingleton: Failed to create singleton %s: %v", formatKey(b.key), err)
		return nil, err
	}
	if created {
		sm.logger.Info("Container.getOrCreateSingleton: Singleton created and cached for %s", formatKey(b.key))
	} else {
		sm.logger.Debug("Container.getOrCreateSingleton: Using cached singleton for %s", formatKey(b.key))
	}
	return v, nil
}

func (sm *scopeManager) createTransient(b Binding, ctx *ScopeContext, create func() (any, error)) (any, error) {
	sm.logger.Debug("Container.createTransient: Creating new transient instance for %s", formatKey(b.key))
	instance, err := create()
	if err != nil {
		sm.logger.Error("Container.createTransient: Failed to create transient instance for %s: %v", formatKey(b.key), err)
		return nil, err
	}
	if b.ownership == ContainerOwned {
		ctx.lifecycle.track(instance)
	}
	sm.logger.Debug("Container.createTransient: Transient instance created for %s", formatKey(b.key))
	return instance, nil
}

func (sm *scopeManager) getOrCreateRequest(b Binding, ctx *ScopeContext, st *resolveState, create func() (any, error)) (any, error) {
	rollback := func(val any) error {
		return disposeOwnedValue(b.ownership, val)
	}
	onCommit := func(val any) bool {
		if b.ownership == ContainerOwned {
			return ctx.lifecycle.track(val)
		}
		return true
	}
	v, created, err := ctx.scoped.getOrCreateWithCommit(b.key, st, func() (any, error) {
		sm.logger.Debug("Container.getOrCreateRequestScoped: Creating new request instance for %s", formatKey(b.key))
		return create()
	}, onCommit, rollback)
	if err != nil {
		sm.logger.Error("Container.getOrCreateRequestScoped: Failed to create request instance for %s: %v", formatKey(b.key), err)
		return nil, err
	}
	if created {
		sm.logger.Debug("Container.getOrCreateRequestScoped: Request instance created and cached for %s", formatKey(b.key))
	} else {
		sm.logger.Debug("Container.getOrCreateRequestScoped: Using cached request instance for %s", formatKey(b.key))
	}
	return v, nil
}

func (sm *scopeManager) getOrCreatePolicy(b Binding, adapter *policyScopeAdapter, ctx *ScopeContext, st *resolveState, create func(*ScopeContext) (any, error)) (any, error) {
	part, err := adapter.policy.Partition(ctx, b.Metadata())
	if err != nil {
		return nil, err
	}
	desc := b.descriptor
	if desc.Partitioned && st != nil {
		for _, cf := range st.captures {
			if cf.hasPart && cf.desc.Partitioned && cf.desc.IsolationDomain == desc.IsolationDomain && cf.partition != part {
				return nil, CaptiveDependencyError{Key: b.key, Path: append([]Key{}, st.stack...)}
			}
		}
	}
	if desc.Kind == LifetimeTransient {
		return sm.createTransient(b, ctx, func() (any, error) {
			return create(ctx)
		})
	}
	ownerCtx := sm.root
	if desc.Kind == LifetimeRequest {
		ownerCtx = ctx
	}
	fullPartition := policyPartition{
		policyID:  adapter.id,
		name:      adapter.policy.Name(),
		partition: part,
	}
	ic, ok := ownerCtx.policyCache(fullPartition)
	if !ok {
		return nil, ErrScopeDisposed
	}
	rollback := func(val any) error {
		return disposeOwnedValue(b.ownership, val)
	}
	onCommit := func(val any) bool {
		if b.ownership == ContainerOwned {
			return ownerCtx.lifecycle.track(val)
		}
		return true
	}
	v, _, err := ic.getOrCreateWithCommit(b.key, st, func() (any, error) {
		if st != nil {
			defer st.pushCapture(desc, part, true)()
		}
		return create(ownerCtx)
	}, onCommit, rollback)
	return v, err
}

func disposeOwnedValue(ownership Ownership, v any) error {
	if ownership != ContainerOwned || v == nil {
		return nil
	}
	if d, ok := v.(Disposable); ok {
		return safeDispose(d)
	}
	return nil
}

func (sm *scopeManager) getOrCreateCustom(b Binding, ctx *ScopeContext, st *resolveState, create func() (any, error)) (any, error) {
	if adapter, ok := b.scope.(*policyScopeAdapter); ok {
		return sm.getOrCreatePolicy(b, adapter, ctx, st, func(_ *ScopeContext) (any, error) {
			return create()
		})
	}
	if atomicScope, ok := b.scope.(AtomicScope); ok {
		return sm.getOrCreateAtomicCustom(b, st, atomicScope, create)
	}
	if instance, ok := b.scope.Get(b.key); ok {
		sm.logger.Debug("Container.getOrCreateScoped: Using cached scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
		return instance, nil
	}
	return sm.getOrCreateLegacyCustom(b, st, create)
}

func (sm *scopeManager) legacyCacheFor(b Binding) (*instanceCache, bool) {
	var cacheKey any = b.id
	if rv := reflect.ValueOf(b.scope); rv.IsValid() && rv.Comparable() {
		cacheKey = b.scope
	}
	sm.legacyMu.Lock()
	defer sm.legacyMu.Unlock()
	if sm.legacyCaches == nil {
		return nil, false
	}
	ic, ok := sm.legacyCaches[cacheKey]
	if !ok {
		ic = newInstanceCache()
		sm.legacyCaches[cacheKey] = ic
	}
	return ic, true
}

func (sm *scopeManager) getOrCreateLegacyCustom(b Binding, st *resolveState, create func() (any, error)) (any, error) {
	ic, ok := sm.legacyCacheFor(b)
	if !ok {
		return nil, ErrScopeDisposed
	}
	rollback := func(val any) error {
		return disposeOwnedValue(b.ownership, val)
	}
	onCommit := func(val any) bool {
		if shouldTrackInContainerLifecycle(b.scope) {
			return sm.trackCustomScopeInstance(b.scope, b.ownership, val)
		}
		return true
	}
	v, _, err := ic.getOrCreateWithCommit(b.key, st, func() (any, error) {
		if existing, ok := b.scope.Get(b.key); ok {
			return existing, nil
		}
		sm.logger.Debug("Container.getOrCreateScoped: Creating new scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
		instance, err := create()
		if err != nil {
			sm.logger.Error("Container.getOrCreateScoped: Failed to create scoped instance for %s: %v", formatKey(b.key), err)
			return nil, err
		}
		b.scope.Set(b.key, instance)
		sm.logger.Debug("Container.getOrCreateScoped: Scoped instance created and cached for %s [scope=%s]", formatKey(b.key), b.scope)
		return instance, nil
	}, onCommit, rollback)
	return v, err
}

func (sm *scopeManager) getOrCreateAtomicCustom(b Binding, st *resolveState, atomicScope AtomicScope, create func() (any, error)) (any, error) {
	if claimer, ok := b.scope.(interface{ claimOwner(*lifecycleManager) error }); ok {
		if err := claimer.claimOwner(sm.root.lifecycle); err != nil {
			return nil, err
		}
	}
	var instance any
	var created bool
	var err error
	rollback := func(v any) error {
		return disposeOwnedValue(b.ownership, v)
	}
	onCommit := func(v any) bool {
		if shouldTrackInContainerLifecycle(b.scope) {
			return sm.trackCustomScopeInstance(b.scope, b.ownership, v)
		}
		return true
	}
	if cas, ok := b.scope.(commitAwareScope); ok {
		instance, created, err = cas.getOrCreateWithCommit(b.key, st, create, onCommit, rollback)
	} else if sas, ok := b.scope.(stateAwareScope); ok {
		instance, created, err = sas.getOrCreateWithState(b.key, st, create)
		if err == nil && created && shouldTrackInContainerLifecycle(b.scope) {
			sm.trackCustomScopeInstance(b.scope, b.ownership, instance)
		}
	} else {
		instance, created, err = atomicScope.GetOrCreate(b.key, create)
		if err == nil && created && shouldTrackInContainerLifecycle(b.scope) {
			sm.trackCustomScopeInstance(b.scope, b.ownership, instance)
		}
	}
	if err != nil {
		sm.logger.Error("Container.getOrCreateAtomicScoped: Failed to create scoped instance for %s [scope=%s]: %v", formatKey(b.key), b.scope, err)
		return nil, err
	}
	if created {
		sm.logger.Debug("Container.getOrCreateAtomicScoped: Scoped instance created and cached for %s [scope=%s]", formatKey(b.key), b.scope)
	} else {
		sm.logger.Debug("Container.getOrCreateAtomicScoped: Using cached scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
	}
	return instance, nil
}

func (sm *scopeManager) trackCustomScopeInstance(scope Scope, ownership Ownership, instance any) bool {
	if ownership == ContainerOwned {
		if !sm.root.lifecycle.track(instance) {
			return false
		}
	}
	if ds, ok := scope.(DisposableScope); ok {
		sm.root.lifecycle.trackScope(ds)
	}
	return true
}

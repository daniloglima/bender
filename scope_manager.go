package bender

import (
	"reflect"
	"sync"
	"sync/atomic"
)

type legacyScopeKey struct {
	scope Scope
	key   Key
}

type scopeManager struct {
	root           *ScopeContext
	singletons     *instanceCache
	logger         Logger
	nextID         atomic.Uint64
	legacyMu       sync.Mutex
	legacyInflight map[legacyScopeKey]*initCall
}

func newScopeManager(logger Logger) *scopeManager {
	root := newRootScopeContext()
	singletons := newInstanceCache()
	root.lifecycle.setOnClose(func() {
		root.closeCaches()
		singletons.close()
	})
	sm := &scopeManager{
		root:           root,
		singletons:     singletons,
		logger:         logger,
		legacyInflight: make(map[legacyScopeKey]*initCall),
	}
	sm.nextID.Store(1)
	return sm
}

func (sm *scopeManager) createChild(parent *ScopeContext) *ScopeContext {
	childLM := newLifecycleManager()
	rel, ok := admitChain(parent)
	if ok {
		if !parent.lifecycle.addChild(childLM) {
			childLM = newDisposedLifecycleManager()
		}
		rel()
	} else {
		childLM = newDisposedLifecycleManager()
	}
	return newChildScopeContext(sm.nextID.Add(1), parent, childLM)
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
	rollback := func(val any) {
		disposeOwnedValue(b.ownership, val)
	}
	v, created, err := sm.singletons.getOrCreateWithRollback(b.key, st, func() (any, error) {
		sm.logger.Info("Container.getOrCreateSingleton: Creating new singleton for %s", formatKey(b.key))
		v, err := create()
		if err != nil {
			return nil, err
		}
		if b.ownership == ContainerOwned {
			sm.root.lifecycle.track(v)
		}
		return v, nil
	}, rollback)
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
	rollback := func(val any) {
		disposeOwnedValue(b.ownership, val)
	}
	v, created, err := ctx.scoped.getOrCreateWithRollback(b.key, st, func() (any, error) {
		sm.logger.Debug("Container.getOrCreateRequestScoped: Creating new request instance for %s", formatKey(b.key))
		v, err := create()
		if err != nil {
			return nil, err
		}
		if b.ownership == ContainerOwned {
			ctx.lifecycle.track(v)
		}
		return v, nil
	}, rollback)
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
	rollback := func(val any) {
		disposeOwnedValue(b.ownership, val)
	}
	v, _, err := ic.getOrCreateWithRollback(b.key, st, func() (any, error) {
		if st != nil {
			defer st.pushCapture(desc, part, true)()
		}
		val, err := create(ownerCtx)
		if err != nil {
			return nil, err
		}
		if b.ownership == ContainerOwned {
			ownerCtx.lifecycle.track(val)
		}
		return val, nil
	}, rollback)
	return v, err
}

func disposeOwnedValue(ownership Ownership, v any) {
	if ownership != ContainerOwned || v == nil {
		return
	}
	if d, ok := v.(Disposable); ok {
		_ = safeDispose(d)
	}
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

func (sm *scopeManager) getOrCreateLegacyCustom(b Binding, st *resolveState, create func() (any, error)) (any, error) {
	rt := reflect.TypeOf(b.scope)
	if rt == nil || !rt.Comparable() {
		sm.logger.Debug("Container.getOrCreateScoped: Creating new scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
		instance, err := create()
		if err != nil {
			sm.logger.Error("Container.getOrCreateScoped: Failed to create scoped instance for %s: %v", formatKey(b.key), err)
			return nil, err
		}
		b.scope.Set(b.key, instance)
		if shouldTrackInContainerLifecycle(b.scope) {
			sm.trackCustomScopeInstance(b.scope, b.ownership, instance)
		}
		return instance, nil
	}

	lk := legacyScopeKey{scope: b.scope, key: b.key}
	sm.legacyMu.Lock()
	if call, ok := sm.legacyInflight[lk]; ok {
		sm.legacyMu.Unlock()
		<-call.done
		return call.val, call.err
	}
	call := &initCall{key: b.key, op: st.op, done: make(chan struct{})}
	sm.legacyInflight[lk] = call
	sm.legacyMu.Unlock()

	var instance any
	var err error
	finished := false
	defer func() {
		sm.legacyMu.Lock()
		delete(sm.legacyInflight, lk)
		if !finished {
			call.val = nil
			call.err = ProviderPanicError{Key: b.key}
		} else {
			call.val = instance
			call.err = err
		}
		close(call.done)
		sm.legacyMu.Unlock()
	}()

	if existing, ok := b.scope.Get(b.key); ok {
		instance = existing
		finished = true
		return existing, nil
	}

	sm.logger.Debug("Container.getOrCreateScoped: Creating new scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
	instance, err = create()
	if err != nil {
		finished = true
		sm.logger.Error("Container.getOrCreateScoped: Failed to create scoped instance for %s: %v", formatKey(b.key), err)
		return nil, err
	}
	b.scope.Set(b.key, instance)
	if shouldTrackInContainerLifecycle(b.scope) {
		sm.trackCustomScopeInstance(b.scope, b.ownership, instance)
	}
	finished = true
	sm.logger.Debug("Container.getOrCreateScoped: Scoped instance created and cached for %s [scope=%s]", formatKey(b.key), b.scope)
	return instance, nil
}

func (sm *scopeManager) getOrCreateAtomicCustom(b Binding, st *resolveState, atomicScope AtomicScope, create func() (any, error)) (any, error) {
	if shouldTrackInContainerLifecycle(b.scope) {
		if claimer, ok := b.scope.(interface{ claimOwner(*lifecycleManager) error }); ok {
			if err := claimer.claimOwner(sm.root.lifecycle); err != nil {
				return nil, err
			}
		}
	}
	var instance any
	var created bool
	var err error
	rollback := func(v any) {
		disposeOwnedValue(b.ownership, v)
	}
	if ras, ok := b.scope.(rollbackAwareScope); ok {
		instance, created, err = ras.getOrCreateWithRollback(b.key, st, create, rollback)
	} else if sas, ok := b.scope.(stateAwareScope); ok {
		instance, created, err = sas.getOrCreateWithState(b.key, st, create)
	} else {
		instance, created, err = atomicScope.GetOrCreate(b.key, create)
	}
	if err != nil {
		sm.logger.Error("Container.getOrCreateAtomicScoped: Failed to create scoped instance for %s [scope=%s]: %v", formatKey(b.key), b.scope, err)
		return nil, err
	}
	if created && shouldTrackInContainerLifecycle(b.scope) {
		sm.trackCustomScopeInstance(b.scope, b.ownership, instance)
	}
	if created {
		sm.logger.Debug("Container.getOrCreateAtomicScoped: Scoped instance created and cached for %s [scope=%s]", formatKey(b.key), b.scope)
	} else {
		sm.logger.Debug("Container.getOrCreateAtomicScoped: Using cached scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
	}
	return instance, nil
}

func (sm *scopeManager) trackCustomScopeInstance(scope Scope, ownership Ownership, instance any) {
	if ownership == ContainerOwned {
		sm.root.lifecycle.track(instance)
	}
	if ds, ok := scope.(DisposableScope); ok {
		sm.root.lifecycle.trackScope(ds)
	}
}

package bender

import "sync/atomic"

type scopeManager struct {
	root       *ScopeContext
	singletons *instanceCache
	logger     Logger
	nextID     atomic.Uint64
}

func newScopeManager(logger Logger) *scopeManager {
	root := newRootScopeContext()
	singletons := newInstanceCache()
	root.lifecycle.setOnClose(func() {
		root.closeCaches()
		singletons.close()
	})
	sm := &scopeManager{
		root:       root,
		singletons: singletons,
		logger:     logger,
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
	v, created, err := sm.singletons.getOrCreate(b.key, st, func() (any, error) {
		sm.logger.Info("Container.getOrCreateSingleton: Creating new singleton for %s", formatKey(b.key))
		v, err := create()
		if err != nil {
			return nil, err
		}
		if b.ownership == ContainerOwned {
			sm.root.lifecycle.track(v)
		}
		return v, nil
	})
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
	v, created, err := ctx.scoped.getOrCreate(b.key, st, func() (any, error) {
		sm.logger.Debug("Container.getOrCreateRequestScoped: Creating new request instance for %s", formatKey(b.key))
		v, err := create()
		if err != nil {
			return nil, err
		}
		if b.ownership == ContainerOwned {
			ctx.lifecycle.track(v)
		}
		return v, nil
	})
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

func (sm *scopeManager) getOrCreatePolicy(b Binding, adapter *policyScopeAdapter, ctx *ScopeContext, st *resolveState, create func() (any, error)) (any, error) {
	part, err := adapter.policy.Partition(ctx, b.Metadata())
	if err != nil {
		return nil, err
	}
	desc := b.descriptor
	if desc.Kind == LifetimeTransient {
		return sm.createTransient(b, ctx, create)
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
	v, _, err := ic.getOrCreate(b.key, st, func() (any, error) {
		val, err := create()
		if err != nil {
			return nil, err
		}
		if b.ownership == ContainerOwned {
			ownerCtx.lifecycle.track(val)
		}
		return val, nil
	})
	return v, err
}

func (sm *scopeManager) getOrCreateCustom(b Binding, ctx *ScopeContext, st *resolveState, create func() (any, error)) (any, error) {
	if adapter, ok := b.scope.(*policyScopeAdapter); ok {
		return sm.getOrCreatePolicy(b, adapter, ctx, st, create)
	}
	if atomicScope, ok := b.scope.(AtomicScope); ok {
		return sm.getOrCreateAtomicCustom(b, st, atomicScope, create)
	}
	if instance, ok := b.scope.Get(b.key); ok {
		sm.logger.Debug("Container.getOrCreateScoped: Using cached scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
		return instance, nil
	}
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
	if sas, ok := b.scope.(stateAwareScope); ok {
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

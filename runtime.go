package bender

type Runtime struct {
	root         *Container
	registry     *Registry
	graph        *compiledGraph
	scopes       *scopeManager
	ops          *operationManager
	resolver     *resolver
	logger       Logger
	strictScopes bool
}

func newRuntime(logger Logger, strictScopes bool, reg *Registry) *Runtime {
	rt := &Runtime{
		registry:     reg,
		graph:        compileGraph(reg),
		scopes:       newScopeManager(logger),
		ops:          newOperationManager(),
		logger:       logger,
		strictScopes: strictScopes,
	}
	rt.resolver = newResolver(rt)
	rt.root = &Container{
		runtime: rt,
		scope:   rt.scopes.root,
	}
	return rt
}

func (rt *Runtime) view(c *Container, st *resolveState) *Container {
	if st.providerDepth == 0 {
		return rt.root
	}
	if st.frame == nil {
		st.frame = &frame{}
		st.frame.active.Store(true)
	}
	return &Container{
		runtime: rt,
		scope:   rt.scopes.root,
		link:    &opLink{op: st.op, stack: append([]Key(nil), st.stack...), frame: st.frame, singletonDepth: st.singletonDepth, customDepth: st.customDepth},
	}
}

package bender

import (
	"fmt"
	"reflect"
)

type Container struct {
	*core
	link *opLink
}

type core struct {
	self     *Container
	root     *Container
	parent   *Container
	registry *Registry
	logger   Logger

	strictScopes bool

	singletons *instanceCache
	scoped     *instanceCache

	lifecycle *lifecycleManager
}

type resolveState struct {
	op             operation
	stack          []Key
	seen           map[Key]bool
	providerDepth  int
	singletonDepth int
	frame          *frame
}

func newContainer(cr *core) *Container {
	c := &Container{core: cr}
	cr.self = c
	return c
}

func (c *Container) newState() *resolveState {
	st := &resolveState{seen: make(map[Key]bool)}
	if l := c.link; l != nil && l.frame.active.Load() {
		st.op = l.op
		st.singletonDepth = l.singletonDepth
		st.stack = append([]Key(nil), l.stack...)
		for _, k := range st.stack {
			st.seen[k] = true
		}
		return st
	}
	st.op = newOperation()
	return st
}

func (c *Container) view(st *resolveState) *Container {
	if st.providerDepth == 0 {
		return c.self
	}
	if st.frame == nil {
		st.frame = &frame{}
		st.frame.active.Store(true)
	}
	return &Container{
		core: c.core,
		link: &opLink{op: st.op, stack: append([]Key(nil), st.stack...), frame: st.frame, singletonDepth: st.singletonDepth},
	}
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

type ContainerOption func(*Container)

var containerKey = keyOfType(typeOf[*Container](), "")

// WithLogger sets a custom logger for the container.
func WithLogger(logger Logger) ContainerOption {
	return func(c *Container) {
		c.logger = logger
	}
}

// WithLogLevel sets the log level for the default logger.
func WithLogLevel(level LogLevel) ContainerOption {
	return func(c *Container) {
		c.logger = NewDefaultLogger(level)
	}
}

// WithDebug enables debug logging (same as WithLogLevel(LogLevelDebug)).
func WithDebug() ContainerOption {
	return WithLogLevel(LogLevelDebug)
}

// WithInfo enables info logging.
func WithInfo() ContainerOption {
	return WithLogLevel(LogLevelInfo)
}

func WithStrictScopes() ContainerOption {
	return func(c *Container) {
		c.strictScopes = true
	}
}

func New(mods ...Module) *Container {
	return NewWithOptions(nil, mods...)
}

func NewWithOptions(opts []ContainerOption, mods ...Module) *Container {
	containerKey := keyOfType(typeOf[*Container](), "")
	temp := &Container{core: &core{
		logger: loggerFromEnv(),
	}}

	for _, opt := range opts {
		opt(temp)
	}

	var b *Binder
	if temp.logger != (NoopLogger{}) {
		b = NewBinderWithLogger(temp.logger)
	} else {
		b = NewBinder()
	}

	b.Install(mods...)

	root := newContainer(&core{
		singletons:   newInstanceCache(),
		scoped:       newInstanceCache(),
		lifecycle:    newLifecycleManager(),
		logger:       temp.logger,
		strictScopes: temp.strictScopes,
	})

	root.root = root

	b.bindings[containerKey] = Binding{
		key:       containerKey,
		scope:     SingletonScope(),
		lifetime:  LifetimeApplication,
		ownership: ExternallyOwned,
		provider:  instanceProvider{v: root},
	}
	root.registry = b.Freeze()

	root.logger.Info("Container.NewWithOptions: Created container with %d bindings", root.registry.Len())

	if root.logger != (NoopLogger{}) {
		root.logger.Debug("Container.NewWithOptions: Registered bindings:")
		for _, bd := range root.registry.All() {
			root.logger.Debug("Container.NewWithOptions:   - %s [scope=%s]", formatKey(bd.key), bd.scope)
		}
	}

	return root
}

// Resolve resolves a dependency by type.
// NOTE: Go does not support generic methods, so this is a generic function.
func Resolve[T any](c *Container) (T, error) {
	var zero T

	release, ok := c.admitOp()
	if !ok {
		return zero, ErrContainerDisposed
	}
	defer release()

	st := c.newState()

	k := keyOfType(typeOf[T](), "")

	c.logger.Debug("Container.Resolve: Requesting instance for %s", formatKey(k))

	v, err := c.resolve(k, st)
	if err != nil {
		return zero, err
	}

	c.logger.Debug("Container.Resolve: Successfully resolved %s", formatKey(k))
	if v == nil {
		if isNillableKind(k.t.Kind()) {
			return zero, nil
		}
		return zero, fmt.Errorf("bender: resolved nil value for non-nillable type %s", k.t)
	}
	return v.(T), nil
}

// ResolveNamed resolves a dependency by type and name.
func ResolveNamed[T any](c *Container, name string) (T, error) {
	var zero T

	release, ok := c.admitOp()
	if !ok {
		return zero, ErrContainerDisposed
	}
	defer release()

	st := c.newState()

	k := keyOfType(typeOf[T](), name)

	c.logger.Debug("Container.ResolveNamed: Requesting instance for %s", formatKey(k))

	v, err := c.resolve(k, st)
	if err != nil {
		return zero, err
	}

	c.logger.Debug("Container.ResolveNamed: Successfully resolved %s", formatKey(k))
	if v == nil {
		if isNillableKind(k.t.Kind()) {
			return zero, nil
		}
		return zero, fmt.Errorf("bender: resolved nil value for non-nillable type %s", k.t)
	}
	return v.(T), nil
}

func MustResolve[T any](c *Container) T {
	v, err := Resolve[T](c)
	if err != nil {
		panic(err)
	}
	return v
}

func MustResolveNamed[T any](c *Container, name string) T {
	v, err := ResolveNamed[T](c, name)
	if err != nil {
		panic(err)
	}
	return v
}

// CreateScope creates a new scoped container (child).
// This is the primary way to create request-scoped or custom-scoped containers.
func (c *Container) CreateScope() *Container {
	c.logger.Debug("Container.CreateScope: Creating new scoped container")
	childLM := newLifecycleManager()
	admitted := false
	if c.root != nil && c.root != c.self {
		if c.root.lifecycle != nil && c.root.lifecycle.admit() {
			admitted = c.lifecycle != nil && c.lifecycle.addChild(childLM)
			c.root.lifecycle.release()
		}
	} else if c.lifecycle != nil {
		admitted = c.lifecycle.addChild(childLM)
	}
	if !admitted {
		childLM = newDisposedLifecycleManager()
	}
	return newContainer(&core{
		root:       c.root,
		parent:     c.self,
		registry:   c.registry,
		singletons: c.root.singletons,
		scoped:     newInstanceCache(),
		lifecycle:  childLM,
		logger:     c.logger,
	})
}

func (c *Container) admitOp() (func(), bool) {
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

// Dispose releases all disposable instances managed by this container.
// Should be called when the scope is done (e.g., end of request).
func (c *Container) Dispose() error {
	if c.link != nil && c.link.frame.active.Load() {
		return ErrReentrantDispose
	}
	if c.lifecycle != nil {
		c.logger.Debug("Container.Dispose: Disposing scoped instances")
		err := c.lifecycle.dispose()
		if errorsIsReentrant(err) {
			return err
		}
		if c.scoped != nil {
			c.scoped.close()
		}
		if c.parent == nil && c.singletons != nil {
			c.singletons.close()
		}
		return err
	}
	return nil
}

func errorsIsReentrant(err error) bool {
	return err == ErrReentrantDispose
}

func (c *Container) enterCallback() func() {
	if c == nil {
		return func() {}
	}
	leaveSelf := c.lifecycle.enterCallback()
	if c.root != nil && c.root != c.self && c.root.lifecycle != nil {
		leaveRoot := c.root.lifecycle.enterCallback()
		return func() {
			leaveRoot()
			leaveSelf()
		}
	}
	return leaveSelf
}

// NewTransientScope returns a child container.
// Deprecated: Use CreateScope() instead.
func (c *Container) NewTransientScope() *Container {
	c.logger.Debug("Container.NewTransientScope: Creating new transient scope (deprecated, use CreateScope)")
	return c.CreateScope()
}

// NewSingletonScope also returns a child container.
// Deprecated: Use CreateScope() instead.
func (c *Container) NewSingletonScope() *Container {
	c.logger.Debug("Container.NewSingletonScope: Creating new singleton scope (deprecated, use CreateScope)")
	return c.CreateScope()
}

func (c *Container) resolve(k Key, st *resolveState) (any, error) {
	if k == containerKey {
		return c.root.view(st), nil
	}

	if st.seen[k] {
		cycle := append([]Key{}, st.stack...)
		cycle = append(cycle, k)
		c.logger.Error("Container.resolve: Dependency cycle detected: %s", formatPath(cycle))
		return nil, CycleError{Cycle: cycle}
	}

	st.seen[k] = true
	st.stack = append(st.stack, k)
	defer func() {
		st.stack = st.stack[:len(st.stack)-1]
		delete(st.seen, k)
	}()

	b, ok := c.registry.Lookup(k)
	if !ok {
		path := append([]Key{}, st.stack[:len(st.stack)-1]...)
		c.logger.Error("Container.resolve: Missing binding for %s, path: %s", formatKey(k), formatPath(path))
		return nil, MissingBindingError{Key: k, Path: path}
	}

	c.logger.Debug("Container.resolve: Resolving dependency %s [scope=%s, depth=%d]", formatKey(k), b.scope, len(st.stack))

	if isBuiltinRequest(b.scope) {
		if st.singletonDepth > 0 {
			path := append([]Key{}, st.stack...)
			c.logger.Error("Container.resolve: Singleton cannot capture request-scoped %s, path: %s", formatKey(k), formatPath(path))
			return nil, CaptiveDependencyError{Key: k, Path: path}
		}
		if c.parent == nil && c.root.strictScopes {
			return nil, ScopeRequiredError{Key: k, Path: append([]Key{}, st.stack...)}
		}
	}

	switch {
	case isBuiltinSingleton(b.scope):
		return c.getOrCreateSingleton(b, st)
	case isBuiltinTransient(b.scope):
		return c.createTransient(b, st)
	default:
		return c.getOrCreateScoped(b, st)
	}
}

func (c *Container) getOrCreateSingleton(b Binding, st *resolveState) (any, error) {
	v, created, err := c.root.singletons.getOrCreate(b.key, st, func() (any, error) {
		c.logger.Info("Container.getOrCreateSingleton: Creating new singleton for %s", formatKey(b.key))
		st.singletonDepth++
		defer func() { st.singletonDepth-- }()
		v, err := b.provider.Provide(c.root, st)
		if err != nil {
			return nil, err
		}
		if b.ownership == ContainerOwned {
			c.root.lifecycle.track(v)
		}
		return v, nil
	})
	if err != nil {
		c.logger.Error("Container.getOrCreateSingleton: Failed to create singleton %s: %v", formatKey(b.key), err)
		return nil, err
	}

	if created {
		c.logger.Info("Container.getOrCreateSingleton: Singleton created and cached for %s", formatKey(b.key))
	} else {
		c.logger.Debug("Container.getOrCreateSingleton: Using cached singleton for %s", formatKey(b.key))
	}
	return v, nil
}

func (c *Container) createTransient(b Binding, st *resolveState) (any, error) {
	c.logger.Debug("Container.createTransient: Creating new transient instance for %s", formatKey(b.key))

	instance, err := b.provider.Provide(c, st)
	if err != nil {
		c.logger.Error("Container.createTransient: Failed to create transient instance for %s: %v", formatKey(b.key), err)
		return nil, err
	}

	if b.ownership == ContainerOwned {
		c.lifecycle.track(instance)
	}

	c.logger.Debug("Container.createTransient: Transient instance created for %s", formatKey(b.key))
	return instance, nil
}

func (c *Container) getOrCreateScoped(b Binding, st *resolveState) (any, error) {
	if isBuiltinRequest(b.scope) {
		return c.getOrCreateRequestScoped(b, st)
	}

	if atomicScope, ok := b.scope.(AtomicScope); ok {
		return c.getOrCreateAtomicScoped(b, st, atomicScope)
	}

	if instance, ok := b.scope.Get(b.key); ok {
		c.logger.Debug("Container.getOrCreateScoped: Using cached scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
		return instance, nil
	}

	c.logger.Debug("Container.getOrCreateScoped: Creating new scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)

	instance, err := b.provider.Provide(c, st)
	if err != nil {
		c.logger.Error("Container.getOrCreateScoped: Failed to create scoped instance for %s: %v", formatKey(b.key), err)
		return nil, err
	}

	b.scope.Set(b.key, instance)

	if shouldTrackInContainerLifecycle(b.scope) {
		c.trackCustomScopeInstance(b.scope, b.ownership, instance)
	}

	c.logger.Debug("Container.getOrCreateScoped: Scoped instance created and cached for %s [scope=%s]", formatKey(b.key), b.scope)
	return instance, nil
}

func (c *Container) getOrCreateAtomicScoped(b Binding, st *resolveState, atomicScope AtomicScope) (any, error) {
	if shouldTrackInContainerLifecycle(b.scope) {
		if claimer, ok := b.scope.(interface{ claimOwner(*lifecycleManager) error }); ok {
			if err := claimer.claimOwner(c.root.lifecycle); err != nil {
				return nil, err
			}
		}
	}

	var instance any
	var created bool
	var err error
	create := func() (any, error) {
		return b.provider.Provide(c, st)
	}
	if sas, ok := b.scope.(stateAwareScope); ok {
		instance, created, err = sas.getOrCreateWithState(b.key, st, create)
	} else {
		instance, created, err = atomicScope.GetOrCreate(b.key, create)
	}
	if err != nil {
		c.logger.Error("Container.getOrCreateAtomicScoped: Failed to create scoped instance for %s [scope=%s]: %v", formatKey(b.key), b.scope, err)
		return nil, err
	}

	if created && shouldTrackInContainerLifecycle(b.scope) {
		c.trackCustomScopeInstance(b.scope, b.ownership, instance)
	}

	if created {
		c.logger.Debug("Container.getOrCreateAtomicScoped: Scoped instance created and cached for %s [scope=%s]", formatKey(b.key), b.scope)
	} else {
		c.logger.Debug("Container.getOrCreateAtomicScoped: Using cached scoped instance for %s [scope=%s]", formatKey(b.key), b.scope)
	}
	return instance, nil
}

func (c *Container) trackCustomScopeInstance(scope Scope, ownership Ownership, instance any) {
	owner := c.root.lifecycle
	if ownership == ContainerOwned {
		owner.track(instance)
	}
	if ds, ok := scope.(DisposableScope); ok {
		owner.trackScope(ds)
	}
}

func (c *Container) getOrCreateRequestScoped(b Binding, st *resolveState) (any, error) {
	v, created, err := c.scoped.getOrCreate(b.key, st, func() (any, error) {
		c.logger.Debug("Container.getOrCreateRequestScoped: Creating new request instance for %s", formatKey(b.key))
		v, err := b.provider.Provide(c, st)
		if err != nil {
			return nil, err
		}
		if b.ownership == ContainerOwned {
			c.lifecycle.track(v)
		}
		return v, nil
	})
	if err != nil {
		c.logger.Error("Container.getOrCreateRequestScoped: Failed to create request instance for %s: %v", formatKey(b.key), err)
		return nil, err
	}

	if created {
		c.logger.Debug("Container.getOrCreateRequestScoped: Request instance created and cached for %s", formatKey(b.key))
	} else {
		c.logger.Debug("Container.getOrCreateRequestScoped: Using cached request instance for %s", formatKey(b.key))
	}
	return v, nil
}

func shouldTrackInContainerLifecycle(scope Scope) bool {
	lifecycleAware, ok := scope.(ContainerLifecycleScope)
	if !ok {
		return false
	}
	return lifecycleAware.TrackInContainer()
}

// Invoke resolves function parameters from the container, calls fn, and returns fn's error (if any).
func (c *Container) Invoke(fn any) error {
	release, ok := c.admitOp()
	if !ok {
		return ErrContainerDisposed
	}
	defer release()

	rv, rt, err := validateFunc(fn, "invoke")
	if err != nil {
		return fmt.Errorf("bender: %w", err)
	}
	errorType := reflect.TypeOf((*error)(nil)).Elem()
	if rt.NumOut() > 1 || (rt.NumOut() == 1 && !rt.Out(0).Implements(errorType)) {
		return fmt.Errorf("bender: invoke function must return nothing or only error")
	}

	st := c.newState()
	defer st.enterProvider()()
	defer c.enterCallback()()

	args := make([]reflect.Value, 0, rt.NumIn())
	for i := 0; i < rt.NumIn(); i++ {
		paramType := rt.In(i)

		v, err := c.resolve(keyOfType(paramType, ""), st)
		if err != nil {
			return err
		}

		arg, err := reflectArg(v, paramType)
		if err != nil {
			return err
		}
		args = append(args, arg)
	}

	out := rv.Call(args)
	if len(out) == 1 {
		return extractError(out[0])
	}

	return nil
}

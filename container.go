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
	self         *Container
	root         *Container
	registry     *Registry
	logger       Logger
	strictScopes bool

	scopes *scopeManager
	scope  *ScopeContext
	ops    *operationManager
}

func newContainer(cr *core) *Container {
	c := &Container{core: cr}
	cr.self = c
	return c
}

func (c *Container) newState() *resolveState {
	return c.ops.newState(c.link)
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

	sm := newScopeManager(temp.logger)
	root := newContainer(&core{
		logger:       temp.logger,
		strictScopes: temp.strictScopes,
		scopes:       sm,
		scope:        sm.root,
		ops:          newOperationManager(),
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
	childScope := c.scopes.createChild(c.scope)
	return newContainer(&core{
		root:     c.root,
		registry: c.registry,
		logger:   c.logger,
		scopes:   c.scopes,
		scope:    childScope,
		ops:      c.root.ops,
	})
}

func (c *Container) admitOp() (func(), bool) {
	return c.ops.admit(c)
}

// Dispose releases all disposable instances managed by this container.
// Should be called when the scope is done (e.g., end of request).
func (c *Container) Dispose() error {
	if c.link != nil && c.link.frame.active.Load() {
		return ErrReentrantDispose
	}
	if c.scopes != nil {
		return c.scopes.dispose(c.scope)
	}
	return nil
}

func (c *Container) RequestDispose() {
	target := c.self
	if target == nil {
		target = c
	}
	go func() {
		_ = target.Dispose()
	}()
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
		if c.scope.IsRoot() && c.root.strictScopes {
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
	return c.scopes.getOrCreateSingleton(b, st, func() (any, error) {
		st.singletonDepth++
		defer func() { st.singletonDepth-- }()
		return b.provider.Provide(c.root, st)
	})
}

func (c *Container) createTransient(b Binding, st *resolveState) (any, error) {
	return c.scopes.createTransient(b, c.scope, func() (any, error) {
		return b.provider.Provide(c, st)
	})
}

func (c *Container) getOrCreateScoped(b Binding, st *resolveState) (any, error) {
	if isBuiltinRequest(b.scope) {
		return c.scopes.getOrCreateRequest(b, c.scope, st, func() (any, error) {
			return b.provider.Provide(c, st)
		})
	}
	return c.scopes.getOrCreateCustom(b, c.scope, st, func() (any, error) {
		return b.provider.Provide(c, st)
	})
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

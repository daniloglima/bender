package bender

import "fmt"

type Container struct {
	runtime *Runtime
	scope   *ScopeContext
	link    *opLink
}

type ContainerOption func(*containerOptions)

type containerOptions struct {
	logger       Logger
	strictScopes bool
}

var containerKey = keyOfType(typeOf[*Container](), "")

// WithLogger sets a custom logger for the container.
func WithLogger(logger Logger) ContainerOption {
	return func(o *containerOptions) {
		o.logger = logger
	}
}

// WithLogLevel sets the log level for the default logger.
func WithLogLevel(level LogLevel) ContainerOption {
	return func(o *containerOptions) {
		o.logger = NewDefaultLogger(level)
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
	return func(o *containerOptions) {
		o.strictScopes = true
	}
}

func New(mods ...Module) *Container {
	return NewWithOptions(nil, mods...)
}

func NewWithOptions(opts []ContainerOption, mods ...Module) *Container {
	cfg := &containerOptions{
		logger: loggerFromEnv(),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}

	var b *Binder
	if cfg.logger != (NoopLogger{}) {
		b = NewBinderWithLogger(cfg.logger)
	} else {
		b = NewBinder()
	}

	b.Install(mods...)

	b.bindings[containerKey] = Binding{
		key:       containerKey,
		scope:     SingletonScope(),
		lifetime:  LifetimeApplication,
		ownership: ExternallyOwned,
		provider:  instanceProvider{},
	}

	rt := newRuntime(cfg.logger, cfg.strictScopes, b.Freeze())

	rt.logger.Info("Container.NewWithOptions: Created container with %d bindings", rt.registry.Len())

	if rt.logger != (NoopLogger{}) {
		rt.logger.Debug("Container.NewWithOptions: Registered bindings:")
		for _, bd := range rt.registry.All() {
			rt.logger.Debug("Container.NewWithOptions:   - %s [scope=%s]", formatKey(bd.key), bd.scope)
		}
	}

	return rt.root
}

// Resolve resolves a dependency by type.
// NOTE: Go does not support generic methods, so this is a generic function.
func Resolve[T any](c *Container) (T, error) {
	return resolveTyped[T](c, "", "Container.Resolve")
}

// ResolveNamed resolves a dependency by type and name.
func ResolveNamed[T any](c *Container, name string) (T, error) {
	return resolveTyped[T](c, name, "Container.ResolveNamed")
}

func resolveTyped[T any](c *Container, name string, opName string) (T, error) {
	var zero T

	release, st, ok := c.runtime.ops.begin(c)
	if !ok {
		return zero, ErrContainerDisposed
	}
	defer release()

	k := keyOfType(typeOf[T](), name)

	c.runtime.logger.Debug("%s: Requesting instance for %s", opName, formatKey(k))

	v, err := c.runtime.resolver.resolveKey(c, k, st)
	if err != nil {
		return zero, err
	}

	c.runtime.logger.Debug("%s: Successfully resolved %s", opName, formatKey(k))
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
	c.runtime.logger.Debug("Container.CreateScope: Creating new scoped container")
	return &Container{
		runtime: c.runtime,
		scope:   c.runtime.scopes.createChild(c.scope),
	}
}

// Dispose releases all disposable instances managed by this container.
// Should be called when the scope is done (e.g., end of request).
func (c *Container) Dispose() error {
	if c.link != nil && c.link.frame.isActive() {
		return ErrReentrantDispose
	}
	if c.runtime != nil && c.runtime.scopes != nil {
		return c.runtime.scopes.dispose(c.scope)
	}
	return nil
}

func (c *Container) RequestDispose() <-chan struct{} {
	if c.runtime != nil && c.runtime.scopes != nil {
		return c.runtime.scopes.requestDispose(c.scope)
	}
	return closedDoneChan
}

func (c *Container) DisposeDone() <-chan struct{} {
	if c.runtime != nil && c.runtime.scopes != nil {
		return c.runtime.scopes.disposeDone(c.scope)
	}
	return closedDoneChan
}

func (c *Container) DisposeErr() error {
	if c.runtime != nil && c.runtime.scopes != nil {
		return c.runtime.scopes.disposeErr(c.scope)
	}
	return nil
}

// NewTransientScope returns a child container.
// Deprecated: Use CreateScope() instead.
func (c *Container) NewTransientScope() *Container {
	c.runtime.logger.Debug("Container.NewTransientScope: Creating new transient scope (deprecated, use CreateScope)")
	return c.CreateScope()
}

// NewSingletonScope also returns a child container.
// Deprecated: Use CreateScope() instead.
func (c *Container) NewSingletonScope() *Container {
	c.runtime.logger.Debug("Container.NewSingletonScope: Creating new singleton scope (deprecated, use CreateScope)")
	return c.CreateScope()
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
	return c.runtime.resolver.invoke(c, fn)
}

# Bender - Dependency Injection Container for Go

Bender is a lightweight dependency injection container for Go with:

- type-safe resolution through generics
- pluggable scopes
- lazy providers
- lifecycle disposal
- cycle detection
- configurable logging

## Install

```bash
go get github.com/daniloglima/bender
```

## Quick Start

```go
package main

import (
    "fmt"

    "github.com/daniloglima/bender"
)

type Config struct {
    DSN string
}

type Repository struct {
    cfg *Config
}

func main() {
    container := bender.New(
        bender.ModuleFunc(func(b *bender.Binder) {
            bender.Provide[*Config](b).
                In(bender.ScopeSingleton).
                Register(func() *Config {
                    return &Config{DSN: "postgres://localhost:5432/app"}
                })

            bender.Provide[*Repository](b).
                In(bender.ScopeTransient).
                Register(func(cfg *Config) *Repository {
                    return &Repository{cfg: cfg}
                })
        }),
    )

    repo := bender.MustResolve[*Repository](container)
    fmt.Println(repo.cfg.DSN)
}
```

## Main Patterns

### Standard `main.go` (single module inline)

Good for small apps and prototypes.

```go
package main

import "github.com/daniloglima/bender"

func main() {
    container := bender.New(
        bender.ModuleFunc(func(b *bender.Binder) {
            bender.Provide[*Config](b).
                In(bender.SingletonScope()).
                Register(NewConfig)

            bender.Provide[*App](b).
                In(bender.SingletonScope()).
                Register(NewApp)
        }),
    )

    app := bender.MustResolve[*App](container)
    app.Run()
}
```

### Modular `main.go` (`di/modules` + `container`)

Recommended for medium/large services.

`di/modules/config_module.go`:

```go
package modules

import "github.com/daniloglima/bender"

func ConfigModule() bender.Module {
    return bender.ModuleFunc(func(b *bender.Binder) {
        bender.Provide[*Config](b).
            In(bender.SingletonScope()).
            Register(NewConfig)
    })
}
```

`di/modules/http_module.go`:

```go
package modules

import "github.com/daniloglima/bender"

func HTTPModule() bender.Module {
    return bender.ModuleFunc(func(b *bender.Binder) {
        bender.Provide[*HTTPServer](b).
            In(bender.SingletonScope()).
            Register(NewHTTPServer)
    })
}
```

`di/container.go`:

```go
package di

import (
    "github.com/daniloglima/bender"
    "github.com/your-org/yourapp/di/modules"
)

func Build() *bender.Container {
    return bender.New(
        modules.ConfigModule(),
        modules.HTTPModule(),
    )
}
```

`cmd/api/main.go`:

```go
package main

import "github.com/your-org/yourapp/di"

func main() {
    container := di.Build()
    server := bender.MustResolve[*HTTPServer](container)
    server.Start()
}
```

### Which one to choose?

- Use standard `main.go` when wiring is small and unlikely to grow.
- Use modular container build when multiple domains/teams need clear ownership.
- In modular mode, keep each `di/modules/*_module.go` focused on one domain or infrastructure concern.

## DI Tool Comparison (Bender vs Wire vs Dig vs Fx)

Inspired by community comparisons such as:
- https://dev.to/rezende79/dependency-injection-in-go-comparing-wire-dig-fx-more-3nkj

| Tool | DI Model | Reflection | Compile-Time Graph Safety | Lifecycle Support | Typical Fit |
| --- | --- | --- | --- | --- | --- |
| **Bender** | Runtime container with typed APIs | Minimal internal reflection (provider invocation) | Partial (type checks + runtime graph checks) | Built-in disposable tracking + scoped disposal | Teams wanting a pragmatic DI container with scopes and low framework lock-in |
| **Wire** | Compile-time code generation | No | Strong (compile-time) | Not built-in as framework lifecycle | Projects prioritizing explicit generated wiring and compile-time guarantees |
| **Dig** | Runtime container | Yes | Runtime only | Basic (container-level) | Flexible runtime wiring and framework internals |
| **Fx** | Runtime framework on top of Dig | Yes | Runtime only | Strong (`OnStart` / `OnStop`, app framework lifecycle) | Large services needing opinionated app lifecycle and modules |

### Practical trade-offs

1. **Bender vs Wire**
   - Bender reduces generator workflow overhead and supports pluggable scopes directly.
   - Wire offers stronger compile-time graph validation via generated code.
2. **Bender vs Dig**
   - Both support runtime wiring.
   - Bender focuses on typed resolution helpers, pluggable scopes, and explicit scope disposal patterns.
3. **Bender vs Fx**
   - Bender is a DI container (lighter, less opinionated).
   - Fx is an application framework (more batteries included, higher adoption overhead).

### Current status note

As of **August 25, 2025**, `google/wire` was archived and is read-only.  
If long-term active maintenance is a hard requirement, consider this in your tool selection.

## Resolution APIs

```go
value, err := bender.Resolve[*MyType](container)
namedValue, err := bender.ResolveNamed[*MyType](container, "primary")

must := bender.MustResolve[*MyType](container)
mustNamed := bender.MustResolveNamed[*MyType](container, "primary")
```

### Concurrency and cycles

- Static cycles inside one resolution return `CycleError`.
- Concurrent initializations waiting on each other (wait-for cycles across goroutines) return `CycleError` instead of deadlocking.
- A `*bender.Container` injected into a provider is bound to the running resolution while the provider executes. Nested `Resolve` calls through it share the dependency path, so re-entrant cycles are reported.
- After the provider returns, the captured container starts a fresh resolution on each call.
- Re-entrant use of a container obtained outside the provider (globals, closures over the root) is not tracked; cycle detection for arbitrary user code is not guaranteed.
- A provider panic propagates unchanged to the goroutine running it. Goroutines waiting on the same initialization receive `ProviderPanicError` (`errors.Is(err, bender.ErrProviderPanicked)`). Nothing is cached, so the next resolution retries. Provider errors are not cached either.

## Bindings

### Default Binding

```go
bender.Provide[*Service](b).
    Register(func(dep *Dependency) *Service {
        return &Service{dep: dep}
    })
```

### Singleton

```go
bender.Provide[*Database](b).
    In(bender.ScopeSingleton).
    Register(func() *Database {
        return &Database{}
    })
```

### Named Bindings

```go
bender.Provide[*Client](b).
    Named("read").
    Register(func() *Client { return NewReadClient() })

bender.Provide[*Client](b).
    Named("write").
    Register(func() *Client { return NewWriteClient() })

readClient, _ := bender.ResolveNamed[*Client](container, "read")
_ = readClient
```

## Scopes

Bender includes:

- `ScopeSingleton`: one instance per root container
- `ScopeTransient`: new instance per resolve
- `ScopeRequest`: one instance per created scope (`CreateScope`)

Prefer helper functions `SingletonScope()`, `TransientScope()`, and `RequestScope()` in new code.

```go
bender.Provide[*RequestContext](b).
    In(bender.ScopeRequest).
    Register(func() *RequestContext {
        return &RequestContext{}
    })

scope := root.CreateScope()
defer scope.Dispose()

ctx1, _ := bender.Resolve[*RequestContext](scope)
ctx2, _ := bender.Resolve[*RequestContext](scope)
// ctx1 == ctx2 inside this scope
```

### Lifetime rules

- Singletons are constructed in the root container, even when first resolved from a child scope. Transients they capture belong to the root lifecycle.
- A singleton cannot depend on a request-scoped binding, directly or through transients. Resolution fails with `CaptiveDependencyError`. Inject a factory and resolve per scope instead (see Lazy Providers).
- Relations to custom scopes are not validated.
- By default the root container acts as an implicit request scope. `WithStrictScopes()` rejects request-scoped resolution on the root with `ErrScopeRequired`.
- `container.Validate()` checks the static graph (missing bindings, cycles, captive dependencies) without running providers. Call it at startup before accepting traffic. Dynamic `Resolve`, `LazyProvider`, and `ScopedProvider` calls inside providers are protected at runtime.

### Custom Scopes

You can implement custom scopes through `Scope`.

For concurrent-safe, single-creation semantics under load, implement `AtomicScope` (or embed `*bender.CacheScope`), or prefer `ScopePolicy` with `PolicyScope(...)` for runtime-isolated partitioned caches.
`AtomicScope.GetOrCreate` **must not** hold a lock while executing `create()`, because `create()` may resolve nested dependencies in the same scope.
`*bender.CacheScope` and `PolicyScope` participate in the container wait-for graph so concurrent cycles across custom scopes and singletons are detected; `*bender.CacheScope` is bound to a single root runtime (`ErrForeignScope` if shared across roots). `ScopePolicy.Partition` must be safe for concurrent calls; partitions with `LifetimeApplication` or `LifetimeCustom` are retained until `root.Dispose()`, so bound partition cardinality in production or use `LifetimeRequest` for per-request state. External `Scope` / `AtomicScope` implementations are legacy contracts that do not propagate resolution identity or guarantee cross-runtime isolation; non-comparable `Scope` values are coordinated per-binding only.

By default, custom scope instances are not tracked by container lifecycle disposal.
If you want container-managed disposal for custom scope instances, implement
`ContainerLifecycleScope` and return `true` from `TrackInContainer()`.

#### How to add a custom scope

1. Embed `*bender.CacheScope` (recommended), or implement `Scope` and `AtomicScope` without holding locks across `create()`.
2. Decide lifecycle behavior:
   - default: custom scope instances are **not** tracked by container disposal
   - opt-in: implement `ContainerLifecycleScope` and return `true`. Custom scopes opted into container lifecycle are owned by the root container (disposed when `root.Dispose()` runs, not by child `CreateScope()` disposal). External instances bound with `Instance` are never disposed by the container. If the scope also implements `DisposableScope` (`Close() error`), `root.Dispose()` closes and invalidates the scope cache before disposing tracked objects so closed scopes cannot serve disposed instances. (`*bender.CacheScope` implements `DisposableScope`.)
3. Bind dependencies using `.In(myScope)`.

Example:

```go
package main

import (
    "github.com/daniloglima/bender"
)

// TenantScope caches one instance per key in this scope object.
type TenantScope struct {
    *bender.CacheScope
}

func NewTenantScope() *TenantScope {
    return &TenantScope{CacheScope: bender.NewCacheScope("tenant")}
}

// Optional: let container Dispose() track instances created in this scope.
func (s *TenantScope) TrackInContainer() bool { return true }

func register(b *bender.Binder) {
    tenantScope := NewTenantScope()

    bender.Provide[*TenantService](b).
        In(tenantScope).
        Register(NewTenantService)
}
```

## Lazy Providers

When a singleton depends on short-lived objects, inject a provider function instead of a concrete instance.

```go
type Server struct {
    serviceProvider bender.LazyProvider[*Service]
}

bender.Provide[bender.LazyProvider[*Service]](b).
    In(bender.ScopeSingleton).
    Register(func(c *bender.Container) bender.LazyProvider[*Service] {
        return bender.ProviderFunc[*Service](c)
    })

bender.Provide[*Server](b).
    In(bender.ScopeSingleton).
    Register(func(p bender.LazyProvider[*Service]) *Server {
        return &Server{serviceProvider: p}
    })
```

For request-scoped dependencies inside a singleton, use `ScopedProvider[T]` and pass the request scope explicitly:

```go
type Handler struct {
    reqCtx bender.ScopedProvider[*RequestContext]
}

bender.Provide[bender.ScopedProvider[*RequestContext]](b).
    In(bender.SingletonScope()).
    Register(func(c *bender.Container) bender.ScopedProvider[*RequestContext] {
        return bender.ScopedProviderFunc[*RequestContext](c)
    })

// Inside a request:
ctx, err := h.reqCtx(reqScope)
```

## Lifecycle Management

If an instance implements `Disposable`, Bender tracks it and calls `Dispose()` when the scope/container is disposed.

```go
type Resource struct{}

func (r *Resource) Dispose() error {
    return nil
}

scope := root.CreateScope()
defer scope.Dispose()
```

Shutdown contract:

- Once `Dispose()` begins, new `Resolve`, `ResolveNamed`, `Invoke`, and `CreateScope` calls fail with `ErrContainerDisposed`.
- Already-admitted resolutions finish before resources are disposed.
- `root.Dispose()` drains and disposes child scopes before disposing root-owned resources. Applications should stop accepting new requests before calling `root.Dispose()`.
- Concurrent `Dispose()` calls wait for the in-progress disposal to finish and share its result.
- Cleanups run in reverse registration order; an error or panic in one `Dispose()` callback does not skip the rest, and all failures are returned via `errors.Join`.
- Providers and `Invoke` callbacks receiving an injected `*Container` must not call `Dispose()` re-entrantly (returns `ErrReentrantDispose`). Use `RequestDispose()` for non-blocking shutdown requests from callbacks or `Disposable.Dispose()`. Spawning a goroutine and blocking on `Dispose()` from a captured outer container reference is not supported and will deadlock.

## Invoke

`Invoke` resolves function parameters from the container and executes the function.

```go
err := container.Invoke(func(repo *Repository) error {
    // use repo
    return nil
})
```

## Logging

Set logging level by environment variable:

```bash
export BENDER_LOG_LEVEL=debug
```

Supported values:

- `none`
- `error`
- `info`
- `debug`

Programmatic configuration:

```go
container := bender.NewWithOptions(
    []bender.ContainerOption{bender.WithLogLevel(bender.LogLevelInfo)},
    MyModule(),
)
```

Detailed policy (levels, message style, and noise control):

- [LOGGING_POLICY.md](./LOGGING_POLICY.md)

Custom `Logger` implementations passed via `WithLogger` must be safe for concurrent use by multiple goroutines.

## Error Types

- `MissingBindingError`
- `CycleError`
- `CaptiveDependencyError`
- `ScopeRequiredError` (`ErrScopeRequired`)
- `ProviderPanicError` (`ErrProviderPanicked`)
- `ErrContainerDisposed`
- `ErrForeignScope`
- `ErrScopeDisposed`
- `ErrReentrantDispose`

## Best Practices

1. Use `ScopeSingleton` for stateless shared services.
2. Use `ScopeTransient` for short-lived operations.
3. Use `ScopeRequest` with `CreateScope()` for per-request state.
4. Use `LazyProvider[T]` when singleton components need transient dependencies.
5. Always call `Dispose()` on created scopes.
6. Enable `debug` logging only for troubleshooting.

## Stability

Bender is ready for early OSS usage. For production adoption, pin versions and review release notes.

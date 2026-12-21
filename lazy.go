package bender

// LazyProvider provides lazy resolution of dependencies.
// This allows injecting a factory function instead of a concrete instance.
type LazyProvider[T any] func() (T, error)
type LazyNamedProvider[T any] func(name string) (T, error)

// ProviderFunc is a helper to create LazyProvider bindings.
func ProviderFunc[T any](c *Container) LazyProvider[T] {
	return func() (T, error) {
		return Resolve[T](c)
	}
}

// ProviderNamedFunc is a helper to create LazyNamedProvider bindings.
func ProviderNamedFunc[T any](c *Container) LazyNamedProvider[T] {
	return func(name string) (T, error) {
		return ResolveNamed[T](c, name)
	}
}

// ProviderOf resolves a LazyProvider for type T from the container.
// This is useful when you want to inject a factory instead of an instance.
func ProviderOf[T any](c *Container) (LazyProvider[T], error) {
	return ProviderFunc[T](c), nil
}

type ScopedProvider[T any] func(scope *Container) (T, error)
type ScopedNamedProvider[T any] func(scope *Container, name string) (T, error)

func ScopedProviderFunc[T any](owner *Container) ScopedProvider[T] {
	return func(scope *Container) (T, error) {
		var zero T
		if scope == nil {
			return zero, ErrScopeRequired
		}
		if owner != nil && scope.runtime != owner.runtime {
			return zero, ErrForeignScope
		}
		return Resolve[T](scope)
	}
}

func ScopedNamedProviderFunc[T any](owner *Container) ScopedNamedProvider[T] {
	return func(scope *Container, name string) (T, error) {
		var zero T
		if scope == nil {
			return zero, ErrScopeRequired
		}
		if owner != nil && scope.runtime != owner.runtime {
			return zero, ErrForeignScope
		}
		return ResolveNamed[T](scope, name)
	}
}

func ScopedProviderOf[T any](owner *Container) (ScopedProvider[T], error) {
	return ScopedProviderFunc[T](owner), nil
}

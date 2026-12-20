package bender

import (
	"errors"
	"fmt"
	"strings"
)

var ErrProviderPanicked = errors.New("bender: provider panicked")

var ErrScopeRequired = errors.New("bender: request-scoped binding requires a scope created with CreateScope")

var ErrContainerDisposed = errors.New("bender: container is disposed")

var ErrForeignScope = errors.New("bender: scope belongs to a different container root")

var ErrScopeDisposed = errors.New("bender: scope is disposed")

var ErrReentrantDispose = errors.New("bender: reentrant dispose is not allowed")

type CaptiveDependencyError struct {
	Key  Key
	Path []Key
}

func (e CaptiveDependencyError) Error() string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("bender: singleton cannot depend on request-scoped %s (name=%q)", e.Key.t, e.Key.name))
	if len(e.Path) > 0 {
		sb.WriteString("\nresolution path:")
		for _, k := range e.Path {
			sb.WriteString("\n  -> ")
			sb.WriteString(fmt.Sprintf("%s (name=%q)", k.t, k.name))
		}
	}
	return sb.String()
}

type ScopeRequiredError struct {
	Key  Key
	Path []Key
}

func (e ScopeRequiredError) Error() string {
	return fmt.Sprintf("%s: %s (name=%q)", ErrScopeRequired.Error(), e.Key.t, e.Key.name)
}

func (e ScopeRequiredError) Unwrap() error {
	return ErrScopeRequired
}

type ProviderPanicError struct {
	Key Key
}

func (e ProviderPanicError) Error() string {
	return fmt.Sprintf("bender: provider for %s (name=%q) panicked during initialization", e.Key.t, e.Key.name)
}

func (e ProviderPanicError) Unwrap() error {
	return ErrProviderPanicked
}

type MissingBindingError struct {
	Key  Key
	Path []Key
}

func (e MissingBindingError) Error() string {
	var sb strings.Builder
	sb.WriteString("bender: missing binding for ")
	sb.WriteString(fmt.Sprintf("%s (name=%q)", e.Key.t, e.Key.name))
	if len(e.Path) > 0 {
		sb.WriteString("\nresolution path:")
		for _, k := range e.Path {
			sb.WriteString("\n  -> ")
			sb.WriteString(fmt.Sprintf("%s (name=%q)", k.t, k.name))
		}
	}
	return sb.String()
}

// MissingBidingError is kept as a compatibility alias.
// Deprecated: use MissingBindingError.
type MissingBidingError = MissingBindingError

type CycleError struct {
	Cycle []Key
}

func (e CycleError) Error() string {
	var sb strings.Builder
	sb.WriteString("bender: dependency cycle detected:\n")
	for _, k := range e.Cycle {
		sb.WriteString("  -> ")
		sb.WriteString(fmt.Sprintf("%s (name=%q)\n", k.t, k.name))
	}
	return sb.String()
}

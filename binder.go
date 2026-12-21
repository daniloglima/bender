package bender

import (
	"fmt"
	"reflect"
	"sync"
)

type Binder struct {
	mu       sync.Mutex
	bindings map[Key]Binding
	logger   Logger
	frozen   bool
}

func NewBinder() *Binder {
	return &Binder{
		bindings: make(map[Key]Binding),
		logger:   NoopLogger{},
	}
}

func NewBinderWithLogger(logger Logger) *Binder {
	return &Binder{
		bindings: make(map[Key]Binding),
		logger:   logger,
	}
}

type BindingBuilder[T any] struct {
	binder       *Binder
	key          Key
	scope        Scope
	ownership    Ownership
	hasOwnership bool
	origin       string
	committed    bool
}

func typeOf[T any]() reflect.Type {
	return reflect.TypeOf((*T)(nil)).Elem()
}

// Provide creates a builder for type T (default scope: transient).
// NOTE: Go does not support generic methods, so this is a generic function.
func Provide[T any](b *Binder) *BindingBuilder[T] {
	k := keyOfType(typeOf[T](), "")
	return &BindingBuilder[T]{
		binder: b,
		key:    k,
		scope:  TransientScope(),
	}
}

// Instance binds a concrete instance as singleton by default.
// NOTE: Go does not support generic methods, so this is a generic function.
func Instance[T any](b *Binder, v T) *BindingBuilder[T] {
	k := keyOfType(typeOf[T](), "")
	b.logger.Debug("Binder.Instance: Binding instance for %s", formatKey(k))
	bb := &BindingBuilder[T]{
		binder:       b,
		key:          k,
		scope:        SingletonScope(),
		ownership:    ExternallyOwned,
		hasOwnership: true,
	}
	bb.commit(instanceProvider{v: v})
	return bb
}

func (bb *BindingBuilder[T]) In(scope Scope) *BindingBuilder[T] {
	if bb.committed {
		panic("bender: binding already committed; configure scope before Register or Instance")
	}
	if scope == nil {
		panic("bender: scope cannot be nil")
	}
	bb.scope = scope
	return bb
}

func (bb *BindingBuilder[T]) Named(name string) *BindingBuilder[T] {
	if bb.committed {
		panic("bender: binding already committed; configure name before Register or Instance")
	}
	bb.key.name = name
	return bb
}

func (bb *BindingBuilder[T]) Origin(origin string) *BindingBuilder[T] {
	if bb.committed {
		panic("bender: binding already committed; configure origin before Register or Instance")
	}
	bb.origin = origin
	return bb
}

func (bb *BindingBuilder[T]) OwnedBy(ownership Ownership) *BindingBuilder[T] {
	if bb.committed {
		panic("bender: binding already committed; configure ownership before Register or Instance")
	}
	bb.ownership = ownership
	bb.hasOwnership = true
	return bb
}

func (bb *BindingBuilder[T]) Instance(v T) *BindingBuilder[T] {
	if bb.committed {
		panic("bender: binding already committed")
	}
	bb.binder.logger.Debug("BindingBuilder.Instance: Binding instance for %s", formatKey(bb.key))
	if !bb.hasOwnership {
		bb.ownership = ExternallyOwned
	}
	bb.commit(instanceProvider{v: v})
	return bb
}

// Register registers a provider function for T.
// fn must be func(...) T or func(...) (T, error).
func (bb *BindingBuilder[T]) Register(fn any) *BindingBuilder[T] {
	if bb.committed {
		panic("bender: binding already committed")
	}
	t := typeOf[T]()
	bb.binder.logger.Debug("BindingBuilder.Register: Registering provider for %s", formatKey(bb.key))
	p, err := newFuncProvider(fn, t)
	if err != nil {
		bb.binder.logger.Error("BindingBuilder.Register: Invalid provider for %s: %v", t, err)
		panic(fmt.Errorf("bender: invalid provider for %s: %w", t, err))
	}
	bb.commit(p)
	return bb
}

func (bb *BindingBuilder[T]) commit(p Provider) {
	if p == nil {
		bb.binder.logger.Error("BindingBuilder.commit: Nil provider for %s", formatKey(bb.key))
		panic("bender: nil provider")
	}

	bb.binder.mu.Lock()
	defer bb.binder.mu.Unlock()

	if bb.binder.frozen {
		panic("bender: binder is frozen")
	}

	desc := descriptorOfScope(bb.scope)
	if desc.Kind > LifetimeCustom {
		panic(fmt.Errorf("bender: invalid lifetime %d", desc.Kind))
	}
	if bb.ownership > ExternallyOwned {
		panic(fmt.Errorf("bender: invalid ownership %d", bb.ownership))
	}

	bd := Binding{
		key:          bb.key,
		scope:        bb.scope,
		lifetime:     desc.Kind,
		descriptor:   desc,
		ownership:    bb.ownership,
		provider:     p,
		origin:       bb.origin,
		dependencies: dependenciesOf(p),
	}

	if _, exists := bb.binder.bindings[bb.key]; exists {
		bb.binder.logger.Error("BindingBuilder.commit: Duplicate binding for %s", formatKey(bb.key))
		panic(fmt.Errorf("bender: duplicate binding for type %s (name=%q)", bb.key.t, bb.key.name))
	}

	bb.binder.bindings[bb.key] = bd
	bb.committed = true
	bb.binder.logger.Info("BindingBuilder.commit: Binding registered for %s [scope=%s]", formatKey(bb.key), bb.scope)
}

func (b *Binder) Freeze() *Registry {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.frozen = true
	return newRegistry(b.bindings)
}

func (b *Binder) Install(mods ...Module) {
	b.mu.Lock()
	frozen := b.frozen
	b.mu.Unlock()
	if frozen {
		panic("bender: binder is frozen")
	}
	b.logger.Info("Binder.Install: Installing %d module(s)", len(mods))
	for _, m := range mods {
		if m == nil {
			b.logger.Debug("Binder.Install: Skipping nil module")
			continue
		}
		b.logger.Info("Binder.Install: Installing module %T", m)
		m.Configure(b)
		b.logger.Debug("Binder.Install: Module %T configured successfully", m)
	}
	b.logger.Info("Binder.Install: All modules installed successfully")
}

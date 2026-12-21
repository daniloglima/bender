package bender

import "sort"

type BindingID int

type BindingMetadata struct {
	ID           BindingID
	Key          Key
	Lifetime     LifetimeDescriptor
	Ownership    Ownership
	Origin       string
	Dependencies []Key
}

type Binding struct {
	id           BindingID
	key          Key
	scope        Scope
	lifetime     Lifetime
	descriptor   LifetimeDescriptor
	ownership    Ownership
	provider     Provider
	origin       string
	dependencies []Key
}

func (b Binding) Metadata() BindingMetadata {
	deps := make([]Key, len(b.dependencies))
	copy(deps, b.dependencies)
	return BindingMetadata{
		ID:           b.id,
		Key:          b.key,
		Lifetime:     b.descriptor,
		Ownership:    b.ownership,
		Origin:       b.origin,
		Dependencies: deps,
	}
}

type Registry struct {
	bindings map[Key]Binding
	ordered  []Binding
}

func newRegistry(src map[Key]Binding) *Registry {
	cloned := make(map[Key]Binding, len(src)+1)
	ordered := make([]Binding, 0, len(src))
	keys := make([]Key, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return formatKey(keys[i]) < formatKey(keys[j])
	})
	for i, k := range keys {
		bd := src[k]
		bd.id = BindingID(i + 1)
		if len(bd.dependencies) > 0 {
			deps := make([]Key, len(bd.dependencies))
			copy(deps, bd.dependencies)
			bd.dependencies = deps
		}
		cloned[k] = bd
		ordered = append(ordered, bd)
	}
	return &Registry{
		bindings: cloned,
		ordered:  ordered,
	}
}

func (r *Registry) Lookup(k Key) (Binding, bool) {
	if r == nil {
		return Binding{}, false
	}
	bd, ok := r.bindings[k]
	return bd, ok
}

func (r *Registry) All() []Binding {
	if r == nil {
		return nil
	}
	out := make([]Binding, len(r.ordered))
	for i, bd := range r.ordered {
		if len(bd.dependencies) > 0 {
			deps := make([]Key, len(bd.dependencies))
			copy(deps, bd.dependencies)
			bd.dependencies = deps
		}
		out[i] = bd
	}
	return out
}

func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	return len(r.ordered)
}

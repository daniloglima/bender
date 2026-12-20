package bender

import "errors"

type validateKey struct {
	key         Key
	inSingleton bool
}

type validator struct {
	c      *Container
	done   map[validateKey]bool
	onPath map[Key]bool
	seen   map[string]bool
	errs   []error
}

func (c *Container) Validate() error {
	v := &validator{
		c:      c,
		done:   make(map[validateKey]bool),
		onPath: make(map[Key]bool),
		seen:   make(map[string]bool),
	}

	for _, bd := range c.registry.All() {
		v.visit(bd.key, nil, false)
	}
	return errors.Join(v.errs...)
}

func (v *validator) report(err error) {
	if v.seen[err.Error()] {
		return
	}
	v.seen[err.Error()] = true
	v.errs = append(v.errs, err)
}

func (v *validator) visit(k Key, parent []Key, inSingleton bool) {
	if k == containerKey {
		return
	}
	path := append(parent[:len(parent):len(parent)], k)

	if v.onPath[k] {
		v.report(CycleError{Cycle: path})
		return
	}

	b, ok := v.c.registry.Lookup(k)
	if !ok {
		v.report(MissingBindingError{Key: k, Path: parent})
		return
	}

	if isBuiltinRequest(b.scope) && inSingleton {
		v.report(CaptiveDependencyError{Key: k, Path: path})
		return
	}
	if isBuiltinSingleton(b.scope) {
		inSingleton = true
	}

	vk := validateKey{key: k, inSingleton: inSingleton}
	if v.done[vk] {
		return
	}

	v.onPath[k] = true
	for _, dep := range b.dependencies {
		v.visit(dep, path, inSingleton)
	}
	v.onPath[k] = false
	v.done[vk] = true
}

func dependenciesOf(p Provider) []Key {
	fp, ok := p.(*funcProvider)
	if !ok {
		return nil
	}
	deps := make([]Key, 0, fp.fnType.NumIn())
	for i := 0; i < fp.fnType.NumIn(); i++ {
		deps = append(deps, keyOfType(fp.fnType.In(i), ""))
	}
	return deps
}

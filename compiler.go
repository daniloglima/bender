package bender

import (
	"errors"
	"reflect"
)

type compiledGraph struct {
	plans         map[Key]*ResolutionPlan
	plansByID     []*ResolutionPlan
	validationErr error
}

func compileGraph(reg *Registry) *compiledGraph {
	all := reg.All()
	cg := &compiledGraph{
		plans:     make(map[Key]*ResolutionPlan, len(all)),
		plansByID: make([]*ResolutionPlan, len(all)+1),
	}

	for _, bd := range all {
		plan := &ResolutionPlan{
			ID:      bd.id,
			Key:     bd.key,
			Binding: bd,
		}
		if fp, ok := bd.provider.(*funcProvider); ok {
			plan.Func = fp
			n := fp.fnType.NumIn()
			plan.DepKeys = make([]Key, n)
			plan.Dependencies = make([]BindingID, n)
			plan.ParamTypes = make([]reflect.Type, n)
			for i := 0; i < n; i++ {
				pt := fp.fnType.In(i)
				dk := keyOfType(pt, "")
				plan.ParamTypes[i] = pt
				plan.DepKeys[i] = dk
				if target, exists := reg.Lookup(dk); exists && dk != containerKey {
					plan.Dependencies[i] = target.id
				}
			}
		}
		cg.plans[bd.key] = plan
		if int(bd.id) < len(cg.plansByID) {
			cg.plansByID[bd.id] = plan
		}
	}

	cg.validationErr = validateRegistry(reg)
	return cg
}

func (cg *compiledGraph) planForKey(k Key) (*ResolutionPlan, bool) {
	if cg == nil {
		return nil, false
	}
	p, ok := cg.plans[k]
	return p, ok
}

func (cg *compiledGraph) planForID(id BindingID) (*ResolutionPlan, bool) {
	if cg == nil || id <= 0 || int(id) >= len(cg.plansByID) {
		return nil, false
	}
	p := cg.plansByID[id]
	return p, p != nil
}

func validateRegistry(reg *Registry) error {
	v := &graphValidator{
		reg:    reg,
		done:   make(map[validateKey]bool),
		onPath: make(map[Key]bool),
		seen:   make(map[string]bool),
	}
	for _, bd := range reg.All() {
		v.visit(bd.key, nil, nil)
	}
	return errors.Join(v.errs...)
}

type graphValidator struct {
	reg    *Registry
	done   map[validateKey]bool
	onPath map[Key]bool
	seen   map[string]bool
	errs   []error
}

func (v *graphValidator) report(err error) {
	if v.seen[err.Error()] {
		return
	}
	v.seen[err.Error()] = true
	v.errs = append(v.errs, err)
}

func (v *graphValidator) visit(k Key, parent []Key, consumer *LifetimeDescriptor) {
	if k == containerKey {
		return
	}
	path := append(parent[:len(parent):len(parent)], k)

	if v.onPath[k] {
		v.report(CycleError{Cycle: path})
		return
	}

	b, ok := v.reg.Lookup(k)
	if !ok {
		v.report(MissingBindingError{Key: k, Path: parent})
		return
	}

	if consumer != nil && !canCapture(*consumer, b.descriptor) {
		v.report(CaptiveDependencyError{Key: k, Path: path})
		return
	}

	nextConsumer := consumer
	if b.lifetime != LifetimeTransient {
		desc := b.descriptor
		nextConsumer = &desc
	}

	var vk validateKey
	if nextConsumer != nil {
		vk = validateKey{
			key:         k,
			hasConsumer: true,
			kind:        nextConsumer.Kind,
			domain:      nextConsumer.IsolationDomain,
			partitioned: nextConsumer.Partitioned,
		}
	} else {
		vk = validateKey{key: k}
	}
	if v.done[vk] {
		return
	}

	v.onPath[k] = true
	for _, dep := range b.dependencies {
		v.visit(dep, path, nextConsumer)
	}
	v.onPath[k] = false
	v.done[vk] = true
}

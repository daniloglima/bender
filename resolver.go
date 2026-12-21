package bender

import (
	"errors"
	"fmt"
	"reflect"
)

type resolver struct {
	rt *Runtime
}

func newResolver(rt *Runtime) *resolver {
	return &resolver{rt: rt}
}

func (r *resolver) resolveKey(c *Container, k Key, st *resolveState) (any, error) {
	if k == containerKey {
		return r.rt.view(c, st), nil
	}

	plan, ok := r.rt.graph.planForKey(k)
	if !ok {
		if st.seen[k] {
			cycle := append([]Key{}, st.stack...)
			cycle = append(cycle, k)
			r.rt.logger.Error("Container.resolve: Dependency cycle detected: %s", formatPath(cycle))
			return nil, CycleError{Cycle: cycle}
		}
		path := append([]Key{}, st.stack...)
		r.rt.logger.Error("Container.resolve: Missing binding for %s, path: %s", formatKey(k), formatPath(path))
		return nil, MissingBindingError{Key: k, Path: path}
	}

	return r.resolvePlan(c, plan, st)
}

func (r *resolver) resolvePlan(c *Container, plan *ResolutionPlan, st *resolveState) (any, error) {
	k := plan.Key
	if st.seen[k] {
		cycle := append([]Key{}, st.stack...)
		cycle = append(cycle, k)
		r.rt.logger.Error("Container.resolve: Dependency cycle detected: %s", formatPath(cycle))
		return nil, CycleError{Cycle: cycle}
	}

	st.seen[k] = true
	st.stack = append(st.stack, k)
	defer func() {
		st.stack = st.stack[:len(st.stack)-1]
		delete(st.seen, k)
	}()

	b := plan.Binding
	r.rt.logger.Debug("Container.resolve: Resolving dependency %s [scope=%s, depth=%d]", formatKey(k), b.scope, len(st.stack))

	for _, cf := range st.captures {
		if !canCapture(cf.desc, b.descriptor) {
			path := append([]Key{}, st.stack...)
			r.rt.logger.Error("Container.resolve: Captive dependency %s, path: %s", formatKey(k), formatPath(path))
			return nil, CaptiveDependencyError{Key: k, Path: path}
		}
	}

	if b.lifetime == LifetimeRequest {
		if c.scope.IsRoot() && r.rt.strictScopes {
			return nil, ScopeRequiredError{Key: k, Path: append([]Key{}, st.stack...)}
		}
	}

	if adapter, ok := b.scope.(*policyScopeAdapter); ok {
		return r.rt.scopes.getOrCreatePolicy(b, adapter, c.scope, st, func(ownerCtx *ScopeContext) (any, error) {
			execContainer := c
			if ownerCtx == r.rt.scopes.root {
				execContainer = c.runtime.root
			}
			return r.executePlan(execContainer, plan, st)
		})
	}

	switch b.lifetime {
	case LifetimeApplication:
		return r.rt.scopes.getOrCreateSingleton(b, st, func() (any, error) {
			defer st.pushCapture(b.descriptor, "", false)()
			return r.executePlan(c.runtime.root, plan, st)
		})
	case LifetimeTransient:
		return r.rt.scopes.createTransient(b, c.scope, func() (any, error) {
			return r.executePlan(c, plan, st)
		})
	case LifetimeRequest:
		return r.rt.scopes.getOrCreateRequest(b, c.scope, st, func() (any, error) {
			defer st.pushCapture(b.descriptor, "", false)()
			return r.executePlan(c, plan, st)
		})
	default:
		return r.rt.scopes.getOrCreateCustom(b, c.scope, st, func() (any, error) {
			defer st.pushCapture(b.descriptor, "", false)()
			return r.executePlan(c.runtime.root, plan, st)
		})
	}
}

func (r *resolver) executePlan(c *Container, plan *ResolutionPlan, st *resolveState) (any, error) {
	if plan.Func == nil {
		return plan.Binding.provider.Provide(c, st)
	}
	return r.callFuncProvider(c, plan, st)
}

func (r *resolver) callFuncProvider(c *Container, plan *ResolutionPlan, st *resolveState) (any, error) {
	defer st.enterProvider()()

	fp := plan.Func
	n := len(plan.ParamTypes)
	args := make([]reflect.Value, 0, n)
	for i := 0; i < n; i++ {
		var v any
		var err error
		if depID := plan.Dependencies[i]; depID > 0 {
			if depPlan, ok := r.rt.graph.planForID(depID); ok {
				v, err = r.resolvePlan(c, depPlan, st)
			} else {
				v, err = r.resolveKey(c, plan.DepKeys[i], st)
			}
		} else {
			v, err = r.resolveKey(c, plan.DepKeys[i], st)
		}
		if err != nil {
			return nil, err
		}
		arg, err := reflectArg(v, plan.ParamTypes[i])
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
	}

	out := fp.fn.Call(args)
	if fp.hasError {
		if err := extractError(out[1]); err != nil {
			if plan.Binding.ownership == ContainerOwned && out[0].IsValid() {
				if !isNillableKind(out[0].Kind()) || !out[0].IsNil() {
					if rbErr := disposeOwnedValue(plan.Binding.ownership, out[0].Interface()); rbErr != nil {
						return nil, errors.Join(err, rbErr)
					}
				}
			}
			return nil, err
		}
	}

	val := out[0]
	if val.Type().AssignableTo(fp.outType) {
		return val.Interface(), nil
	}
	if val.Type().ConvertibleTo(fp.outType) {
		return val.Convert(fp.outType).Interface(), nil
	}
	return nil, fmt.Errorf("provider returned %s not compatible with %s", val.Type(), fp.outType)
}

func (r *resolver) invoke(c *Container, fn any) error {
	release, st, ok := r.rt.ops.begin(c)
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

	defer st.enterProvider()()

	args := make([]reflect.Value, 0, rt.NumIn())
	for i := 0; i < rt.NumIn(); i++ {
		paramType := rt.In(i)
		v, err := r.resolveKey(c, keyOfType(paramType, ""), st)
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

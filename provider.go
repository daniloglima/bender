package bender

import (
	"fmt"
	"reflect"
)

type Provider interface {
	Provide(c *Container, st *resolveState) (any, error)
}

type instanceProvider struct {
	v any
}

func (p instanceProvider) Provide(_ *Container, _ *resolveState) (any, error) {
	return p.v, nil
}

type funcProvider struct {
	fn       reflect.Value
	fnType   reflect.Type
	outType  reflect.Type
	hasError bool
}

func validateFunc(fn any, role string) (reflect.Value, reflect.Type, error) {
	v := reflect.ValueOf(fn)
	if !v.IsValid() || v.Kind() != reflect.Func {
		return reflect.Value{}, nil, fmt.Errorf("%s must be a function, got %T", role, fn)
	}
	if v.IsNil() {
		return reflect.Value{}, nil, fmt.Errorf("%s function cannot be nil", role)
	}
	t := v.Type()
	if t.IsVariadic() {
		return reflect.Value{}, nil, fmt.Errorf("%s function cannot be variadic", role)
	}
	return v, t, nil
}

func newFuncProvider(fn any, outType reflect.Type) (Provider, error) {
	v, t, err := validateFunc(fn, "provider")
	if err != nil {
		return nil, err
	}
	if t.NumOut() == 0 || t.NumOut() > 2 {
		return nil, fmt.Errorf("provider must return (T) or (T, error)")
	}

	if t.NumOut() == 2 {
		if !t.Out(1).Implements(reflect.TypeOf((*error)(nil)).Elem()) {
			return nil, fmt.Errorf("second return value must be of type error")
		}
	}

	if !t.Out(0).AssignableTo(outType) && !t.Out(0).ConvertibleTo(outType) {
		return nil, fmt.Errorf("provider return type %s is not assignable/convertible to %s", t.Out(0), outType)
	}

	return &funcProvider{
		fn:       v,
		fnType:   t,
		outType:  outType,
		hasError: t.NumOut() == 2,
	}, nil

}

func isNillableKind(k reflect.Kind) bool {
	switch k {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return true
	default:
		return false
	}
}

func reflectArg(v any, paramType reflect.Type) (reflect.Value, error) {
	if v == nil {
		if isNillableKind(paramType.Kind()) {
			return reflect.Zero(paramType), nil
		}
		return reflect.Value{}, fmt.Errorf("bender: resolved nil value for non-nillable type %s", paramType)
	}

	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return reflect.Value{}, fmt.Errorf("bender: resolved invalid value for %s", paramType)
	}

	if rv.Type().AssignableTo(paramType) {
		return rv, nil
	}

	if rv.Type().ConvertibleTo(paramType) {
		return rv.Convert(paramType), nil
	}

	return reflect.Value{}, fmt.Errorf("bender: resolved %s but cannot pass to param %s", rv.Type(), paramType)
}

func extractError(v reflect.Value) error {
	if !v.IsValid() {
		return nil
	}
	if isNillableKind(v.Kind()) && v.IsNil() {
		return nil
	}
	return v.Interface().(error)
}

func (p *funcProvider) Provide(c *Container, st *resolveState) (any, error) {
	defer st.enterProvider()()
	defer c.enterCallback()()

	args := make([]reflect.Value, 0, p.fnType.NumIn())
	for i := 0; i < p.fnType.NumIn(); i++ {
		pt := p.fnType.In(i)
		v, err := c.resolve(keyOfType(pt, ""), st)
		if err != nil {
			return nil, err
		}
		arg, err := reflectArg(v, pt)
		if err != nil {
			return nil, err
		}
		args = append(args, arg)
	}

	out := p.fn.Call(args)

	if p.hasError {
		if err := extractError(out[1]); err != nil {
			return nil, err
		}
	}

	val := out[0]

	// assign to requested outType
	if val.Type().AssignableTo(p.outType) {
		return val.Interface(), nil
	}

	if val.Type().ConvertibleTo(p.outType) {
		return val.Convert(p.outType).Interface(), nil
	}

	// shouldn't happen due to validation in NewFuncProvider
	return nil, fmt.Errorf("provider returned %s not compatible with %s", val.Type(), p.outType)
}

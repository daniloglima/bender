package bender

type Lifetime uint8

const (
	LifetimeTransient Lifetime = iota
	LifetimeRequest
	LifetimeApplication
	LifetimeCustom
)

func (l Lifetime) String() string {
	switch l {
	case LifetimeTransient:
		return "transient"
	case LifetimeRequest:
		return "request"
	case LifetimeApplication:
		return "application"
	case LifetimeCustom:
		return "custom"
	default:
		return "unknown"
	}
}

type LifetimeDescriptor struct {
	Kind Lifetime
	Name string
}

func lifetimeOfScope(scope Scope) Lifetime {
	if adapter, ok := scope.(*policyScopeAdapter); ok {
		return adapter.policy.Lifetime().Kind
	}
	switch {
	case isBuiltinTransient(scope):
		return LifetimeTransient
	case isBuiltinRequest(scope):
		return LifetimeRequest
	case isBuiltinSingleton(scope):
		return LifetimeApplication
	default:
		return LifetimeCustom
	}
}

func descriptorOfScope(scope Scope) LifetimeDescriptor {
	name := ""
	if scope != nil {
		name = scope.String()
	}
	return LifetimeDescriptor{
		Kind: lifetimeOfScope(scope),
		Name: name,
	}
}

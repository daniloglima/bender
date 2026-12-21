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
	Kind            Lifetime
	Name            string
	IsolationDomain string
	Partitioned     bool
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
	if adapter, ok := scope.(*policyScopeAdapter); ok {
		desc := adapter.policy.Lifetime()
		if desc.Name == "" {
			desc.Name = adapter.policy.Name()
		}
		if desc.IsolationDomain == "" {
			if desc.Partitioned || desc.Kind == LifetimeRequest || desc.Kind == LifetimeCustom {
				desc.IsolationDomain = adapter.policy.Name()
			} else {
				desc.IsolationDomain = desc.Kind.String()
			}
		}
		return desc
	}
	switch {
	case isBuiltinTransient(scope):
		return LifetimeDescriptor{
			Kind:            LifetimeTransient,
			Name:            "transient",
			IsolationDomain: "transient",
		}
	case isBuiltinRequest(scope):
		return LifetimeDescriptor{
			Kind:            LifetimeRequest,
			Name:            "request",
			IsolationDomain: "request",
			Partitioned:     true,
		}
	case isBuiltinSingleton(scope):
		return LifetimeDescriptor{
			Kind:            LifetimeApplication,
			Name:            "singleton",
			IsolationDomain: "application",
		}
	default:
		name := ""
		if scope != nil {
			name = scope.String()
		}
		return LifetimeDescriptor{
			Kind:            LifetimeCustom,
			Name:            name,
			IsolationDomain: name,
		}
	}
}

func canCapture(consumer, dep LifetimeDescriptor) bool {
	if dep.Kind == LifetimeTransient || consumer.Kind == LifetimeTransient {
		return true
	}
	if dep.Kind == LifetimeApplication && !dep.Partitioned {
		return true
	}
	if dep.Kind == LifetimeRequest {
		if consumer.Kind != LifetimeRequest {
			return false
		}
		if consumer.Partitioned && dep.Partitioned && consumer.IsolationDomain != dep.IsolationDomain {
			return false
		}
		return true
	}
	if consumer.Kind == LifetimeRequest {
		return true
	}
	if dep.Partitioned {
		if !consumer.Partitioned {
			return false
		}
		return consumer.IsolationDomain == dep.IsolationDomain
	}
	return true
}

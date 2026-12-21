package bender

type PartitionKey struct {
	Policy    string
	Partition string
	Key       Key
}

type ScopePolicy interface {
	Name() string
	Partition(ctx *ScopeContext, meta BindingMetadata) (string, error)
	Lifetime() LifetimeDescriptor
}

type policyScopeAdapter struct {
	policy ScopePolicy
}

func PolicyScope(policy ScopePolicy) Scope {
	if policy == nil {
		panic("bender: scope policy cannot be nil")
	}
	return &policyScopeAdapter{policy: policy}
}

func (s *policyScopeAdapter) Get(_ Key) (any, bool) {
	return nil, false
}

func (s *policyScopeAdapter) Set(_ Key, _ any) {}

func (s *policyScopeAdapter) String() string {
	return s.policy.Name()
}

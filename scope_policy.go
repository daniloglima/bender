package bender

import "sync/atomic"

type PartitionKey struct {
	Policy    string
	Partition string
	Key       Key
}

type policyPartition struct {
	policyID  uint64
	name      string
	partition string
}

type ScopePolicy interface {
	Name() string
	Partition(ctx *ScopeContext, meta BindingMetadata) (string, error)
	Lifetime() LifetimeDescriptor
}

var nextPolicyID atomic.Uint64

type policyScopeAdapter struct {
	id     uint64
	name   string
	policy ScopePolicy
}

func PolicyScope(policy ScopePolicy) Scope {
	if policy == nil {
		panic("bender: scope policy cannot be nil")
	}
	return &policyScopeAdapter{
		id:     nextPolicyID.Add(1),
		name:   policy.Name(),
		policy: policy,
	}
}

func (s *policyScopeAdapter) Get(_ Key) (any, bool) {
	return nil, false
}

func (s *policyScopeAdapter) Set(_ Key, _ any) {}

func (s *policyScopeAdapter) String() string {
	return s.name
}

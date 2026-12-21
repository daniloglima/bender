package bender

// Scope defines the lifecycle strategy for a dependency.
type Scope interface {
	// Get retrieves an instance from this scope's cache, if applicable.
	// Returns (instance, true) if found, (nil, false) otherwise.
	Get(key Key) (any, bool)

	// Set stores an instance in this scope's cache, if applicable.
	Set(key Key, instance any)

	// String returns the name of this scope for debugging.
	String() string
}

// AtomicScope can provide atomic per-key creation semantics.
// When implemented, Bender calls GetOrCreate to avoid duplicate construction
// under concurrent resolution.
type AtomicScope interface {
	GetOrCreate(key Key, create func() (any, error)) (instance any, created bool, err error)
}

// ContainerLifecycleScope allows a custom scope to opt in to container-managed
// lifecycle tracking (Disposable handling). By default, custom scopes are not
// tracked by containers.
type ContainerLifecycleScope interface {
	TrackInContainer() bool
}

type DisposableScope interface {
	Close() error
}

type stateAwareScope interface {
	getOrCreateWithState(key Key, st *resolveState, create func() (any, error)) (any, bool, error)
}

type commitAwareScope interface {
	getOrCreateWithCommit(key Key, st *resolveState, create func() (any, error), onCommit func(any) bool, rollback func(any) error) (any, bool, error)
}

// ScopeKind is a backward-compatible type alias for predefined scopes.
type ScopeKind = Scope

type CacheScope struct {
	name  string
	cache *instanceCache
	owner *lifecycleManager
}

func NewCacheScope(name string) *CacheScope {
	return &CacheScope{
		name:  name,
		cache: newInstanceCache(),
	}
}

func (s *CacheScope) String() string {
	return s.name
}

func (s *CacheScope) Get(key Key) (any, bool) {
	return s.cache.get(key)
}

func (s *CacheScope) Set(key Key, instance any) {
	s.cache.set(key, instance)
}

func (s *CacheScope) GetOrCreate(key Key, create func() (any, error)) (any, bool, error) {
	return s.cache.getOrCreate(key, nil, create)
}

func (s *CacheScope) claimOwner(owner *lifecycleManager) error {
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	if s.cache.closed {
		return ErrScopeDisposed
	}
	if s.owner != nil && s.owner != owner {
		return ErrForeignScope
	}
	s.owner = owner
	return nil
}

func (s *CacheScope) getOrCreateWithState(key Key, st *resolveState, create func() (any, error)) (any, bool, error) {
	return s.cache.getOrCreate(key, st, create)
}

func (s *CacheScope) getOrCreateWithCommit(key Key, st *resolveState, create func() (any, error), onCommit func(any) bool, rollback func(any) error) (any, bool, error) {
	return s.cache.getOrCreateWithCommit(key, st, create, onCommit, rollback)
}

func (s *CacheScope) Evict(key Key) {
	s.cache.evict(key)
}

func (s *CacheScope) Close() error {
	s.cache.close()
	return nil
}

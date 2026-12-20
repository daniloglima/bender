package bender_test

import (
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type reqUser struct{ ID int64 }
type captiveSingleton struct{ User *reqUser }
type captiveTransient struct{ User *reqUser }
type captiveViaTransient struct{ T *captiveTransient }

func userModule(next *atomic.Int64) bender.Module {
	return bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*reqUser](b).In(bender.RequestScope()).Register(func() *reqUser {
			return &reqUser{ID: next.Add(1)}
		})
	})
}

func TestSingletonRejectsRequestDependency(t *testing.T) {
	var next atomic.Int64
	root := bender.New(userModule(&next), bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*captiveSingleton](b).In(bender.SingletonScope()).Register(func(u *reqUser) *captiveSingleton {
			return &captiveSingleton{User: u}
		})
	}))

	scope := root.CreateScope()
	_, err := bender.Resolve[*captiveSingleton](scope)
	var ce bender.CaptiveDependencyError
	require.ErrorAs(t, err, &ce)
	assert.Contains(t, err.Error(), "reqUser")
	assert.Equal(t, int64(0), next.Load())
}

func TestSingletonRejectsTransitiveRequestDependency(t *testing.T) {
	var next atomic.Int64
	root := bender.New(userModule(&next), bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*captiveTransient](b).Register(func(u *reqUser) *captiveTransient {
			return &captiveTransient{User: u}
		})
		bender.Provide[*captiveViaTransient](b).In(bender.SingletonScope()).Register(func(tr *captiveTransient) *captiveViaTransient {
			return &captiveViaTransient{T: tr}
		})
	}))

	scope := root.CreateScope()
	_, err := bender.Resolve[*captiveViaTransient](scope)
	var ce bender.CaptiveDependencyError
	require.ErrorAs(t, err, &ce)
	assert.GreaterOrEqual(t, len(ce.Path), 3)

	tr, err := bender.Resolve[*captiveTransient](scope)
	require.NoError(t, err)
	assert.NotNil(t, tr.User)
}

type ownedTransient struct{ disposed *atomic.Int64 }

func (o *ownedTransient) Dispose() error {
	o.disposed.Add(1)
	return nil
}

type transientOwner struct{ T *ownedTransient }

func TestSingletonOwnsCapturedTransient(t *testing.T) {
	var disposed atomic.Int64
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*ownedTransient](b).Register(func() *ownedTransient {
			return &ownedTransient{disposed: &disposed}
		})
		bender.Provide[*transientOwner](b).In(bender.SingletonScope()).Register(func(tr *ownedTransient) *transientOwner {
			return &transientOwner{T: tr}
		})
	}))

	scope := root.CreateScope()
	_, err := bender.Resolve[*transientOwner](scope)
	require.NoError(t, err)

	require.NoError(t, scope.Dispose())
	assert.Equal(t, int64(0), disposed.Load())

	require.NoError(t, root.Dispose())
	assert.Equal(t, int64(1), disposed.Load())
}

type userRepo struct{}
type userHandler struct {
	Repo *userRepo
	User *reqUser
}

func TestRequestScopeIsolatedAcrossUsers(t *testing.T) {
	var next atomic.Int64
	root := bender.New(userModule(&next), bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*userRepo](b).In(bender.SingletonScope()).Register(func() *userRepo { return &userRepo{} })
		bender.Provide[*userHandler](b).Register(func(r *userRepo, u *reqUser) *userHandler {
			return &userHandler{Repo: r, User: u}
		})
	}))

	s1, s2 := root.CreateScope(), root.CreateScope()
	h1 := bender.MustResolve[*userHandler](s1)
	h2 := bender.MustResolve[*userHandler](s2)

	assert.Same(t, h1.Repo, h2.Repo)
	assert.NotSame(t, h1.User, h2.User)
	assert.Same(t, h1.User, bender.MustResolve[*reqUser](s1))
	assert.Same(t, h2.User, bender.MustResolve[*reqUser](s2))
}

func TestStrictScopesRejectRequestOnRoot(t *testing.T) {
	var next atomic.Int64
	root := bender.NewWithOptions([]bender.ContainerOption{bender.WithStrictScopes()}, userModule(&next))

	_, err := bender.Resolve[*reqUser](root)
	require.ErrorIs(t, err, bender.ErrScopeRequired)

	_, err = bender.Resolve[*reqUser](root.CreateScope())
	require.NoError(t, err)
}

func TestValidateReportsCaptiveDependency(t *testing.T) {
	var next atomic.Int64
	root := bender.New(userModule(&next), bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*captiveTransient](b).Register(func(u *reqUser) *captiveTransient {
			return &captiveTransient{User: u}
		})
		bender.Provide[*captiveViaTransient](b).In(bender.SingletonScope()).Register(func(tr *captiveTransient) *captiveViaTransient {
			return &captiveViaTransient{T: tr}
		})
	}))

	err := root.Validate()
	var ce bender.CaptiveDependencyError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, int64(0), next.Load())
}

type valMissing struct{}
type valNeedsMissing struct{}

func TestValidateReportsMissingAndCycles(t *testing.T) {
	root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
		bender.Provide[*valNeedsMissing](b).Register(func(_ *valMissing) *valNeedsMissing { return &valNeedsMissing{} })
		bender.Provide[*cycleA](b).Register(func(dep *cycleB) *cycleA { return &cycleA{b: dep} })
		bender.Provide[*cycleB](b).Register(func(dep *cycleA) *cycleB { return &cycleB{a: dep} })
	}))

	err := root.Validate()
	var mbe bender.MissingBindingError
	require.ErrorAs(t, err, &mbe)
	var ce bender.CycleError
	require.ErrorAs(t, err, &ce)

	require.NoError(t, bender.New().Validate())
}

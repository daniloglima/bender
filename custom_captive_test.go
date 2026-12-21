package bender_test

import (
	"sync/atomic"
	"testing"

	"github.com/daniloglima/bender"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type captiveReqAuth struct {
	UserID int64
}

type captiveWorkspaceService struct {
	Auth *captiveReqAuth
}

type captiveCustomTransient struct {
	Auth *captiveReqAuth
}

type captiveWorkspaceViaTransient struct {
	T *captiveCustomTransient
}

type wsCaptivePolicy struct{ id string }

func (p *wsCaptivePolicy) Name() string { return "ws-captive" }
func (p *wsCaptivePolicy) Partition(_ *bender.ScopeContext, _ bender.BindingMetadata) (string, error) {
	return p.id, nil
}
func (p *wsCaptivePolicy) Lifetime() bender.LifetimeDescriptor {
	return bender.LifetimeDescriptor{Kind: bender.LifetimeCustom, Name: "ws-captive"}
}

func TestCustomLifetimeRejectsRequestCapture(t *testing.T) {
	var next atomic.Int64
	wsScope := bender.PolicyScope(&wsCaptivePolicy{id: "ws-1"})

	t.Run("direct", func(t *testing.T) {
		root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*captiveReqAuth](b).In(bender.RequestScope()).Register(func() *captiveReqAuth {
				return &captiveReqAuth{UserID: next.Add(1)}
			})
			bender.Provide[*captiveWorkspaceService](b).In(wsScope).Register(func(a *captiveReqAuth) *captiveWorkspaceService {
				return &captiveWorkspaceService{Auth: a}
			})
		}))

		var ce bender.CaptiveDependencyError
		require.ErrorAs(t, root.Validate(), &ce)

		_, err := bender.Resolve[*captiveWorkspaceService](root.CreateScope())
		require.ErrorAs(t, err, &ce)
	})

	t.Run("transitive via transient", func(t *testing.T) {
		root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*captiveReqAuth](b).In(bender.RequestScope()).Register(func() *captiveReqAuth {
				return &captiveReqAuth{UserID: next.Add(1)}
			})
			bender.Provide[*captiveCustomTransient](b).Register(func(a *captiveReqAuth) *captiveCustomTransient {
				return &captiveCustomTransient{Auth: a}
			})
			bender.Provide[*captiveWorkspaceViaTransient](b).In(wsScope).Register(func(tr *captiveCustomTransient) *captiveWorkspaceViaTransient {
				return &captiveWorkspaceViaTransient{T: tr}
			})
		}))

		var ce bender.CaptiveDependencyError
		require.ErrorAs(t, root.Validate(), &ce)

		_, err := bender.Resolve[*captiveWorkspaceViaTransient](root.CreateScope())
		require.ErrorAs(t, err, &ce)
	})

	t.Run("dynamic via injected container", func(t *testing.T) {
		cacheScope := bender.NewCacheScope("custom-dyn")
		root := bender.New(bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*captiveReqAuth](b).In(bender.RequestScope()).Register(func() *captiveReqAuth {
				return &captiveReqAuth{UserID: next.Add(1)}
			})
			bender.Provide[*captiveWorkspaceService](b).In(cacheScope).Register(func(c *bender.Container) (*captiveWorkspaceService, error) {
				a, err := bender.Resolve[*captiveReqAuth](c)
				if err != nil {
					return nil, err
				}
				return &captiveWorkspaceService{Auth: a}, nil
			})
		}))

		_, err := bender.Resolve[*captiveWorkspaceService](root.CreateScope())
		var ce bender.CaptiveDependencyError
		require.ErrorAs(t, err, &ce)
	})
}

func TestWorkspacePolicyDoesNotShareRequestContext(t *testing.T) {
	var next atomic.Int64
	wsScope := bender.PolicyScope(&wsCaptivePolicy{id: "ws-shared"})

	type workspaceHandler struct {
		getAuth bender.ScopedProvider[*captiveReqAuth]
	}

	root := bender.NewWithOptions(
		[]bender.ContainerOption{bender.WithStrictScopes()},
		bender.ModuleFunc(func(b *bender.Binder) {
			bender.Provide[*captiveReqAuth](b).In(bender.RequestScope()).Register(func() *captiveReqAuth {
				return &captiveReqAuth{UserID: next.Add(1)}
			})
			bender.Provide[bender.ScopedProvider[*captiveReqAuth]](b).In(bender.SingletonScope()).Register(func(c *bender.Container) bender.ScopedProvider[*captiveReqAuth] {
				return bender.ScopedProviderFunc[*captiveReqAuth](c)
			})
			bender.Provide[*workspaceHandler](b).In(wsScope).Register(func(sp bender.ScopedProvider[*captiveReqAuth]) *workspaceHandler {
				return &workspaceHandler{getAuth: sp}
			})
		}),
	)

	require.NoError(t, root.Validate())

	req1 := root.CreateScope()
	req2 := root.CreateScope()

	h1 := bender.MustResolve[*workspaceHandler](req1)
	h2 := bender.MustResolve[*workspaceHandler](req2)
	assert.Same(t, h1, h2)

	u1, err := h1.getAuth(req1)
	require.NoError(t, err)
	u2, err := h2.getAuth(req2)
	require.NoError(t, err)

	assert.NotSame(t, u1, u2)
	assert.Equal(t, int64(1), u1.UserID)
	assert.Equal(t, int64(2), u2.UserID)
}

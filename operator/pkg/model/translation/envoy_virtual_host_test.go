package translation

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ccfish2/controllerPoweredByDI/shared/model"
)

func TestEnvoyHTTPRoutesPreservesGatewayRuleIdentity(t *testing.T) {
	backend := model.Backend{
		Name:      "backend",
		Namespace: "default",
		Port:      &model.BackendPort{Port: 8080},
	}
	newRoute := func(source string, rule int) model.HTTPRoute {
		return model.HTTPRoute{
			Source:     source,
			SourceRule: rule,
			PathMatch:  model.StringMatch{Prefix: "/"},
			Backends:   []model.Backend{backend},
			Hostnames:  []string{"example.com"},
		}
	}

	t.Run("separate rules from one HTTPRoute", func(t *testing.T) {
		routes := envoyHTTPRoutes([]model.HTTPRoute{
			newRoute("default/route", 0),
			newRoute("default/route", 1),
		}, nil, false, 80)

		require.Len(t, routes, 2)
	})

	t.Run("aggregate distinct HTTPRoutes", func(t *testing.T) {
		routes := envoyHTTPRoutes([]model.HTTPRoute{
			newRoute("default/route-a", 0),
			newRoute("default/route-b", 0),
		}, nil, false, 80)

		require.Len(t, routes, 1)
		require.Len(t, routes[0].GetRoute().GetWeightedClusters().GetClusters(), 2)
	})

	t.Run("deduplicate listener replicas", func(t *testing.T) {
		routes := envoyHTTPRoutes([]model.HTTPRoute{
			newRoute("default/route", 0),
			newRoute("default/route", 0),
		}, nil, false, 80)

		require.Len(t, routes, 1)
		require.NotNil(t, routes[0].GetRoute().GetCluster())
	})
}

package nodeagent

import (
	"context"
	"testing"

	sharednp "github.com/ccfish2/controllerPoweredByDI/shared/networkpolicy"
	"github.com/stretchr/testify/require"
)

type proxyStub struct{ calls *[]string }

func (p proxyStub) Prepare(context.Context, sharednp.NodePolicyConfig) error {
	*p.calls = append(*p.calls, "proxy-prepare")
	return nil
}
func (p proxyStub) Commit(context.Context, sharednp.NodePolicyConfig) error {
	*p.calls = append(*p.calls, "proxy-commit")
	return nil
}

type nftStub struct{ calls *[]string }

func (n nftStub) Apply(context.Context, sharednp.NodePolicyConfig) error {
	*n.calls = append(*n.calls, "nft-apply")
	return nil
}

func TestApplyOrdersProxyAndNFTables(t *testing.T) {
	var calls []string
	a, err := New("worker-a", proxyStub{&calls}, nftStub{&calls})
	require.NoError(t, err)
	err = a.Apply(context.Background(), sharednp.NodePolicyConfig{NodeName: "worker-a", Revision: "sha256:one"})
	require.NoError(t, err)
	require.Equal(t, []string{"proxy-prepare", "nft-apply", "proxy-commit"}, calls)
}

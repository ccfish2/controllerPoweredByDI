package main

import (
	"testing"

	"github.com/ccfish2/controllerPoweredByDI/agent/ebpf"
	"github.com/ccfish2/controllerPoweredByDI/agent/nftables"
	"github.com/stretchr/testify/require"
)

func TestEnvBool(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		fallback bool
		want     bool
		wantErr  bool
	}{
		{name: "uses fallback", fallback: true, want: true},
		{name: "parses false", value: "false"},
		{name: "parses true", value: "true", want: true},
		{name: "rejects invalid value", value: "sometimes", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("NFTABLES_DRY_RUN", tt.value)
			got, err := envBool("NFTABLES_DRY_RUN", tt.fallback)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestSelectBackendDefaultsToEBPF(t *testing.T) {
	backend, name, err := selectBackend("", "", false)
	require.NoError(t, err)
	require.Equal(t, "ebpf", name)
	require.IsType(t, (*ebpf.Manager)(nil), backend)
}

func TestSelectBackendCanEnableNFTables(t *testing.T) {
	backend, name, err := selectBackend("nftables", "nft", true)
	require.NoError(t, err)
	require.Equal(t, "nftables", name)
	require.IsType(t, (*nftables.Manager)(nil), backend)
}

func TestSelectBackendRejectsUnknownBackend(t *testing.T) {
	backend, _, err := selectBackend("iptables", "", false)
	require.Error(t, err)
	require.Nil(t, backend)
}

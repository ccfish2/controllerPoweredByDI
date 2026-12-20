package networkpolicy

import (
	"strings"
	"testing"

	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/require"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlLog "sigs.k8s.io/controller-runtime/pkg/log"
)

func TestRegisterLogsWhenNetworkPolicyControllerIsDisabled(t *testing.T) {
	var logLines []string
	logger := funcr.New(func(prefix, args string) {
		logLines = append(logLines, prefix+args)
	}, funcr.Options{Verbosity: 1})
	previousLogger := ctrlLog.Log
	ctrl.SetLogger(logger)
	t.Cleanup(func() { ctrl.SetLogger(previousLogger) })

	require.NoError(t, register(params{Config: Config{Enabled: false}}))

	logOutput := strings.Join(logLines, "\n")
	require.Contains(t, logOutput, "NetworkPolicy controller registration starting")
	require.Contains(t, logOutput, `"enabled"=false`)
	require.Contains(t, logOutput, "NetworkPolicy controller disabled")
	require.Contains(t, logOutput, "enable-network-policy-controller=false")
}

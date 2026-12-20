package networkpolicy

import (
	"strings"
	"sync"
	"testing"

	hivecell "github.com/ccfish2/infra/pkg/hive/cell"
	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	metricserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

var (
	controllerRuntimeLogCapture struct {
		sync.Mutex
		target func(string)
	}
	controllerRuntimeLoggerOnce sync.Once
	controllerRuntimeTestLogger logr.Logger
)

func captureControllerRuntimeLogs(t *testing.T, target func(string)) logr.Logger {
	controllerRuntimeLoggerOnce.Do(func() {
		controllerRuntimeTestLogger = funcr.New(func(prefix, args string) {
			controllerRuntimeLogCapture.Lock()
			currentTarget := controllerRuntimeLogCapture.target
			controllerRuntimeLogCapture.Unlock()
			if currentTarget != nil {
				currentTarget(prefix + args)
			}
		}, funcr.Options{Verbosity: 1})
		ctrl.SetLogger(controllerRuntimeTestLogger)
	})
	controllerRuntimeLogCapture.Lock()
	controllerRuntimeLogCapture.target = target
	controllerRuntimeLogCapture.Unlock()
	t.Cleanup(func() {
		controllerRuntimeLogCapture.Lock()
		controllerRuntimeLogCapture.target = nil
		controllerRuntimeLogCapture.Unlock()
	})
	return controllerRuntimeTestLogger
}

func TestRegisterLogsWhenNetworkPolicyControllerIsDisabled(t *testing.T) {
	var logLines []string
	captureControllerRuntimeLogs(t, func(line string) { logLines = append(logLines, line) })

	require.NoError(t, register(params{Config: Config{Enabled: false}}))

	logOutput := strings.Join(logLines, "\n")
	require.Contains(t, logOutput, "NetworkPolicy controller registration starting")
	require.Contains(t, logOutput, `"enabled"=false`)
	require.Contains(t, logOutput, "NetworkPolicy controller disabled")
	require.Contains(t, logOutput, "enable-network-policy-controller=false")
}

func TestRegisterSetsUpNetworkPolicyController(t *testing.T) {
	var logLines []string
	logger := captureControllerRuntimeLogs(t, func(line string) { logLines = append(logLines, line) })

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, networkingv1.AddToScheme(scheme))
	mgr, err := ctrl.NewManager(&rest.Config{Host: "https://127.0.0.1:1"}, ctrl.Options{
		Scheme:                 scheme,
		Logger:                 logger,
		Metrics:                metricserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)

	hub := NewStreamHub()
	require.NoError(t, register(params{
		Lifecycle: hivecell.NewDefaultLifecycle(nil, 0, 0),
		Manager:   mgr,
		Publisher: hub,
		Hub:       hub,
		Config:    Config{Enabled: true, GRPCAddress: "127.0.0.1:0"},
	}))

	logOutput := strings.Join(logLines, "\n")
	require.Contains(t, logOutput, "NetworkPolicy controller registration starting")
	require.Contains(t, logOutput, "NetworkPolicy SetupWithManager started")
	require.Contains(t, logOutput, "NetworkPolicy watch registered")
	require.Contains(t, logOutput, "NetworkPolicy SetupWithManager finished")
}

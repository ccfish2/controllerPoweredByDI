package networkpolicy

import (
	"bytes"
	"sync"
	"testing"

	hivecell "github.com/ccfish2/infra/pkg/hive/cell"
	"github.com/ccfish2/infra/pkg/logging"
	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlconfig "sigs.k8s.io/controller-runtime/pkg/config"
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

type synchronizedLogBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *synchronizedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func captureConfiguredNetworkPolicyLogger(t *testing.T) *synchronizedLogBuffer {
	logger := logging.DefaultLogger
	previousOutput := logger.Out
	standardLogger := logrus.StandardLogger()
	previousLevel := standardLogger.GetLevel()
	output := &synchronizedLogBuffer{}
	logger.SetOutput(output)
	standardLogger.SetLevel(logrus.PanicLevel)
	t.Cleanup(func() {
		logger.SetOutput(previousOutput)
		standardLogger.SetLevel(previousLevel)
	})
	return output
}

func TestRegisterLogsWhenNetworkPolicyControllerIsDisabled(t *testing.T) {
	logOutput := captureConfiguredNetworkPolicyLogger(t)

	require.NoError(t, register(params{Config: Config{Enabled: false}}))

	require.Contains(t, logOutput.String(), "NetworkPolicy controller registration started")
	require.Contains(t, logOutput.String(), "enabled=false")
	require.Contains(t, logOutput.String(), "NetworkPolicy controller disabled")
	require.Contains(t, logOutput.String(), "enable-network-policy-controller=false")
}

func TestRegisterSetsUpNetworkPolicyController(t *testing.T) {
	logOutput := captureConfiguredNetworkPolicyLogger(t)
	logger := captureControllerRuntimeLogs(t, func(string) {})

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, networkingv1.AddToScheme(scheme))
	skipNameValidation := true
	mgr, err := ctrl.NewManager(&rest.Config{Host: "https://127.0.0.1:1"}, ctrl.Options{
		Scheme:                 scheme,
		Logger:                 logger,
		Metrics:                metricserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             ctrlconfig.Controller{SkipNameValidation: &skipNameValidation},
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

	require.Contains(t, logOutput.String(), "NetworkPolicy controller registration started")
	require.Contains(t, logOutput.String(), "NetworkPolicy SetupWithManager call started")
	require.Contains(t, logOutput.String(), "NetworkPolicy SetupWithManager call returned")
	require.Contains(t, logOutput.String(), "NetworkPolicy controller registration completed")
}

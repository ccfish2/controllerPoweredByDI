package webhook

import (
	"context"

	"github.com/sirupsen/logrus"
	"github.com/spf13/pflag"
	"k8s.io/apimachinery/pkg/runtime"
	ctrlwebhook "sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/ccfish2/infra/pkg/hive/cell"
	"github.com/ccfish2/infra/pkg/hive/job"
	dolphinv1 "github.com/ccfish2/infra/pkg/k8s/apis/dolphin.io/v1"
)

const validatePath = "/validate-dolphin-io-v1-dolphinenvoyconfig"

type Config struct {
	WebhookEnabled bool   `mapstructure:"webhook-enabled"`
	WebhookPort    int    `mapstructure:"webhook-port"`
	WebhookCertDir string `mapstructure:"webhook-cert-dir"`
}

var defaultConfig = Config{
	WebhookEnabled: false, // opt in per environment while rolling out
	WebhookPort:    9444,
	WebhookCertDir: "/tmp/k8s-webhook-server/serving-certs", // expects tls.crt / tls.key
}

func (c Config) Flags(f *pflag.FlagSet) {
	f.Bool("webhook-enabled", c.WebhookEnabled, "Serve the DolphinEnvoyConfig validating admission webhook")
	f.Int("webhook-port", c.WebhookPort, "Port for the admission webhook server")
	f.String("webhook-cert-dir", c.WebhookCertDir, "Directory containing tls.crt and tls.key for the webhook server")
}

var Cell = cell.Module("dec-webhook", "Admission webhook for DolphinEnvoyConfig",
	cell.Config(defaultConfig),
	cell.Invoke(registerWebhook),
)

type params struct {
	cell.In

	Logger      logrus.FieldLogger
	JobRegistry job.Registry
	Health      cell.Health
	Cfg         Config
}

func registerWebhook(p params) error {
	if !p.Cfg.WebhookEnabled {
		p.Logger.Info("DolphinEnvoyConfig admission webhook disabled")
		return nil
	}

	scheme := runtime.NewScheme()
	if err := dolphinv1.AddToScheme(scheme); err != nil {
		return err
	}

	srv := ctrlwebhook.NewServer(ctrlwebhook.Options{
		Port:    p.Cfg.WebhookPort,
		CertDir: p.Cfg.WebhookCertDir,
	})
	srv.Register(validatePath,
		admission.WithValidator[*dolphinv1.DolphinEnvoyConfig](scheme, decValidator{}))

	g := p.JobRegistry.NewGroup(p.Health)
	g.Add(job.OneShot("dec-webhook", func(ctx context.Context, _ cell.HealthReporter) error {
		p.Logger.Infof("Starting DolphinEnvoyConfig admission webhook on :%d", p.Cfg.WebhookPort)
		return srv.Start(ctx)
	}))
	return nil
}

package main

import (
	"flag"
	"fmt"
	"os"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"github.com/go-logr/logr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/BobbyHo/namespace-controller/internal/controllers/namespace"
	"github.com/BobbyHo/namespace-controller/internal/controllers/namespaceclass"
	ctrlscheme "github.com/BobbyHo/namespace-controller/scheme"
)

// Config holds all runtime configuration for the controller manager.
type Config struct {
	MetricsAddr          string
	HealthProbeAddr      string
	EnableLeaderElection bool
}

func main() {
	cfg := &Config{}

	flag.StringVar(&cfg.MetricsAddr, "metrics-bind-address", ":8080", "The address the metrics endpoint binds to.")
	flag.StringVar(&cfg.HealthProbeAddr, "health-probe-bind-address", ":8081", "The address the health probe endpoint binds to.")
	flag.BoolVar(&cfg.EnableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")

	// zap.Options.BindFlags registers --zap-log-level, --zap-devel, --zap-encoder,
	// and --zap-stacktrace-level so log verbosity can be tuned at the command line.
	zapOpts := zap.Options{}
	zapOpts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))
	setupLog := ctrl.Log.WithName("setup")

	if err := run(cfg, setupLog); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

func run(cfg *Config, log logr.Logger) error {
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme: ctrlscheme.Scheme,
		Metrics: metricsserver.Options{
			BindAddress: cfg.MetricsAddr,
		},
		HealthProbeBindAddress: cfg.HealthProbeAddr,
		LeaderElection:         cfg.EnableLeaderElection,
		LeaderElectionID:       "namespace-controller.bobbyho.io",
	})
	if err != nil {
		return fmt.Errorf("unable to create manager: %w", err)
	}

	// nsEventHandler is the bridge between the two controllers: the NamespaceClass
	// reconciler sends signals on it; the Namespace reconciler listens on it.
	nsEventHandler := &namespace.EventHandler{}

	if err = (&namespace.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr, nsEventHandler); err != nil {
		return fmt.Errorf("unable to create Namespace controller: %w", err)
	}

	if err = (&namespaceclass.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr, nsEventHandler); err != nil {
		return fmt.Errorf("unable to create NamespaceClass controller: %w", err)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("unable to set up health check: %w", err)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return fmt.Errorf("unable to set up ready check: %w", err)
	}

	log.Info("starting manager",
		"metrics-bind-address", cfg.MetricsAddr,
		"health-probe-bind-address", cfg.HealthProbeAddr,
		"leader-election", cfg.EnableLeaderElection,
	)
	return mgr.Start(ctrl.SetupSignalHandler())
}

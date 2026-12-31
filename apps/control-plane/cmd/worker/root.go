package worker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/claudecode"
	workerconfig "github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/credential"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/keys"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/models"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/opencode"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/proxy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/boxd"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/exedev"
	"github.com/ivaldibuild/ivaldi/pkg/env"
	"github.com/ivaldibuild/ivaldi/pkg/httplog"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
)

// NewWorkerCommand starts a worker, which reports version to the control plane.
func NewWorkerCommand(version string) *cobra.Command {
	return &cobra.Command{
		Use:   "worker",
		Short: "Start the Ivaldi worker",
		// Errors here come from configuration or startup, not from how the
		// command was called.
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd, version)
		},
	}
}

func run(cmd *cobra.Command, version string) error {
	path, err := cmd.Flags().GetString("config")
	if err != nil {
		return err
	}
	var cfg workerconfig.Config
	if err := env.Load(&cfg, env.Options{YAMLPath: path}); err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := cfg.Worker.CheckKeyFiles(); err != nil {
		return err
	}
	logger, err := newLogger(cfg.Logging, cfg.Worker.LogFilePrefix)
	if err != nil {
		return fmt.Errorf("create logger: %w", err)
	}
	masker := redact.NewMasker()
	logger = redact.NewMaskingLogger(logger, masker)
	defer func() { _ = logger.Sync() }()

	creds, err := credential.New(credential.Config{
		ControlPlaneURL: cfg.Worker.ControlPlaneURL,
		CAFile:          cfg.Worker.CAFile,
		Store:           credential.NewFileStore(cfg.Worker.StateFile),
		Enrolment:       credential.NewEnrolmentTokens(cfg.Worker.EnrolmentToken.Reveal(), cfg.Worker.EnrolmentTokenFile),
		Logger:          logger,
	})
	if err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	controlPlane := controlplane.New(cfg.Worker.ControlPlaneURL, creds.Client())
	workerKeys := keys.New(keys.Options{
		Config: cfg.Worker,
		Fetch:  controlPlane.PoolKeys,
		Logger: logger,
		Masker: masker,
	})
	// It reaches model providers and the gateway, with none of the worker's own
	// credentials.
	transport, err := credential.NewTransport(cfg.Worker.CAFile)
	if err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	provider, err := newProvider(cfg.Worker.Sandbox, workerKeys)
	if err != nil {
		return err
	}
	options := worker.Options{
		Version:      version,
		Credentials:  creds,
		ControlPlane: controlPlane,
		Logger:       logger,
		Keys:         workerKeys,
		Models: models.New(models.Options{
			Keys:      workerKeys,
			Transport: transport,
			Report:    controlPlane.ReportModels,
			Logger:    logger,
		}),
	}
	if provider == nil {
		logger.Warn("this worker runs no Sessions, because worker.sandbox sets up no provider")
	} else {
		client := worker.Client{BaseURL: cfg.Worker.ControlPlaneURL, HTTP: creds.Client()}
		options.Outbound = provider.Outbound()
		options.Sandboxes = provider
		options.SessionStatuses = client
		options.Sessions = newSessions(cfg.Worker, workerKeys, provider, client, transport, logger)
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal ends the process at once, rather than after its Sessions.
	context.AfterFunc(ctx, stop)
	return serve(ctx, worker.New(options), cfg.Worker, logger)
}

// newSessions joins what running a Session takes. client authenticates as the
// worker, and transport adds no credential: the proxy adds each Session's own.
func newSessions(cfg workerconfig.Worker, workerKeys *keys.Keys, provider sandbox.Provider, client worker.Client, transport http.RoundTripper, logger logging.Logger) *worker.Sessions {
	proxies := proxy.New(cfg, workerKeys, transport)
	return worker.NewSessions(worker.SessionOptions{
		Client:    client,
		Logger:    logger,
		Harnesses: map[string]worker.Harness{"opencode": opencode.New(), "claude-code": claudecode.New()},
		Machines:  sandbox.Config{Provider: provider},
		Proxy: func(in worker.Input) (http.Handler, error) {
			return proxies.Session(proxy.Session{
				Spec:        in.Session,
				Credentials: in.Credentials,
				Mask:        in.Mask,
				MayPush:     in.MayPush,
				Logger:      in.Logger,
			})
		},
		Max: cfg.MaxSessions,
	})
}

// newProvider returns the sandbox provider that is set up, or defaultProvider.
func newProvider(cfg workerconfig.Sandbox, workerKeys *keys.Keys) (sandbox.Provider, error) {
	refused := func() { workerKeys.Refused() }
	switch cfg.Kind() {
	case workerconfig.ProviderBoxd:
		return boxd.New(boxd.Config{
			APIURL:  cfg.Boxd.APIURL,
			Org:     cfg.Boxd.Org,
			Key:     workerKeys.Sandbox,
			Refused: refused,
		})
	case workerconfig.ProviderExedev:
		return exedev.New(exedev.Config{Token: workerKeys.Sandbox, Refused: refused})
	default:
		return defaultProvider(), nil
	}
}

// serve runs the worker beside its health server until ctx ends or either fails.
func serve(ctx context.Context, w worker.Worker, cfg workerconfig.Worker, logger logging.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.HealthHost, strconv.Itoa(cfg.HealthPort)),
		Handler:           httplog.Middleware(logger, httplog.SkipPaths(worker.HealthPath, worker.ReadyPath))(w.HealthHandler()),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	listener, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("worker: health server: %w", err)
	}
	logger.Info("worker started", logging.F("control_plane_url", cfg.ControlPlaneURL), logging.F("health_addr", srv.Addr))

	served, worked := make(chan error, 1), make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	go func() { worked <- w.Run(ctx) }()

	var failure error
	select {
	case err := <-served:
		failure = fmt.Errorf("worker: health server: %w", err)
	case <-ctx.Done():
	}
	cancel()

	shutdownCtx, done := context.WithTimeout(context.WithoutCancel(ctx), cfg.ShutdownTimeout)
	defer done()
	select {
	case err := <-worked:
		failure = errors.Join(failure, err)
	case <-shutdownCtx.Done():
		failure = errors.Join(failure, errors.New("worker: did not stop within worker.shutdown_timeout"))
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		failure = errors.Join(failure, fmt.Errorf("worker: shutdown: %w", err))
	}
	return failure
}

// newLogger builds the worker's logger from the shared logging settings and
// the worker's own file prefix.
func newLogger(c workerconfig.Logging, filePrefix string) (logging.Logger, error) {
	opts := logging.NewLoggerOptions().
		SetLogLevel(c.Level).
		SetLogOutput(c.Output).
		SetLogFormat(c.Format).
		SetLogFilePrefix(filePrefix).
		SetLogDirectory(c.Directory).
		SetMaxFileSize(c.MaxFileSizeMB).
		SetMaxAge(c.MaxAgeDays)
	return logging.NewLogger(opts)
}

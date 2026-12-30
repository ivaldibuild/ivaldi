// Package models asks the providers of a worker's model credentials which
// models its keys can use, and reports them to the control plane, so that the
// web app can suggest them. Nothing else depends on the lists: a Session runs
// on any model that its provider accepts.
package models

import (
	"context"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/bedrock"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/controlplane"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	// checkInterval is how often the worker looks whether a credential is new
	// or changed, which asks no provider.
	checkInterval = 15 * time.Second
	// listInterval is how old a list may get.
	listInterval = time.Hour
	// listRetry spaces out requests to a provider that gave no list.
	listRetry = 5 * time.Minute

	reportRetry = time.Minute
	// unsupportedRetry applies to a control plane too old to take the report.
	unsupportedRetry = time.Hour
)

// Keys are the worker's model credentials.
type Keys interface {
	ModelNames() []string
	Model(name string) (config.ModelCredential, string, error)
}

// Options are what New builds Models from.
type Options struct {
	Keys Keys
	// Transport reaches the providers.
	Transport http.RoundTripper
	Report    func(context.Context, w.ModelsReport) error
	Logger    logging.Logger
}

// Models keeps the lists of the worker's model credentials.
type Models struct {
	aws bedrock.Providers
	Options
	client *http.Client
	lists  map[string]modelList // by credential name
}

// modelList is what a provider last listed for a key.
type modelList struct {
	credential config.ModelCredential
	key        string
	models     []string
	refreshAt  time.Time
}

// New returns Models that knows no list until Run.
func New(o Options) *Models {
	return &Models{
		Options: o,
		// A redirect could send the key to another server.
		client: &http.Client{Transport: o.Transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		lists: make(map[string]modelList),
	}
}

// Run keeps the lists and reports them when they change, until ctx ends. It
// must not run twice at the same time.
func (m *Models) Run(ctx context.Context) {
	// The first report is sent even when it is empty, to replace one from
	// before a restart.
	var reported *w.ModelsReport
	var reportAt time.Time
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		m.refresh(ctx)
		report := m.report()
		if ctx.Err() == nil && !reflect.DeepEqual(reported, &report) && !time.Now().Before(reportAt) {
			if err := m.Report(ctx, report); err == nil {
				reported = &report
			} else {
				reportAt = time.Now().Add(m.reportFailed(ctx, err))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// reportFailed logs why a report failed, and returns when to send it again.
func (m *Models) reportFailed(ctx context.Context, err error) time.Duration {
	if ctx.Err() != nil {
		return 0
	}
	if controlplane.HasStatus(err, http.StatusNotFound) {
		m.Logger.Info("the control plane is too old to take the list of models")
		return unsupportedRetry
	}
	m.Logger.Warn("could not report the models that the keys can use", logging.F("error", err), logging.F("retry_in", reportRetry))
	return reportRetry
}

// refresh asks for the lists that are missing, old, or of another key.
func (m *Models) refresh(ctx context.Context) {
	names := m.Keys.ModelNames()
	lists := make([]modelList, len(names))
	var asking sync.WaitGroup
	for i, name := range names {
		credential, key, err := m.Keys.Model(name)
		if err != nil {
			continue // the heartbeat reports why
		}
		if credential.Auth == config.ClaudeSubscription {
			continue // Personal subscriptions authorize Claude Code inference only.
		}
		before := m.lists[name]
		if before.credential != credential || before.key != key {
			before = modelList{credential: credential, key: key}
		}
		lists[i] = before
		if time.Now().Before(before.refreshAt) {
			continue
		}
		asking.Go(func() {
			models, err := m.list(ctx, name, credential, key)
			if err != nil {
				if ctx.Err() == nil {
					m.Logger.Warn("could not list the models of a model credential", logging.F("name", name),
						logging.F("error", err), logging.F("retry_in", listRetry))
				}
				lists[i].refreshAt = time.Now().Add(listRetry)
				return
			}
			lists[i].models, lists[i].refreshAt = models, time.Now().Add(listInterval)
		})
	}
	asking.Wait()

	m.lists = make(map[string]modelList, len(names))
	for i, name := range names {
		m.lists[name] = lists[i]
	}
}

func (m *Models) report() w.ModelsReport {
	report := w.ModelsReport{Credentials: []w.CredentialModels{}}
	left := w.MaxReportedModels
	for _, name := range m.Keys.ModelNames() {
		models := m.lists[name].models
		models = models[:min(len(models), left)]
		if len(models) == 0 {
			continue
		}
		left -= len(models)
		report.Credentials = append(report.Credentials, w.CredentialModels{Credential: name, Models: models})
	}
	return report
}

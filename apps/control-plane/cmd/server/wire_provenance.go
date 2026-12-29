package server

import (
	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/provenance/changes"
	provenancepg "github.com/ivaldibuild/ivaldi-control-plane/internal/provenance/postgres"
)

// wireProvenance builds the provenance capability's Change service and HTTP
// API. Delivery reads recorded Changes through it, so it is wired before
// delivery.
func (a *app) wireProvenance() error {
	repository := provenancepg.NewChangeRepository(a.db)
	service, err := changes.NewChangeService(
		changes.WithChangeRepo(repository),
		changes.WithAuthorizer(a.authz),
		changes.WithTransactor(a.tx),
		changes.WithOutboxRecorder(a.outbox),
		changes.WithAuditRecorder(a.audit),
	)
	if err != nil {
		return err
	}
	a.merges, err = changes.NewMergeRecorder(repository, change.Writer{Tx: a.tx, Outbox: a.outbox, Audit: a.audit})
	if err != nil {
		return err
	}
	a.changes = service
	a.services.changes = service
	return nil
}

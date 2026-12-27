package server

import (
	"fmt"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/change"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/config"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials/brokers"
	credentialspg "github.com/ivaldibuild/ivaldi-control-plane/internal/credentials/postgres"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials/revocation"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/credentials/workergrants"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner/poolkeys"
	"github.com/ivaldibuild/ivaldi/pkg/events"
	"github.com/ivaldibuild/ivaldi/pkg/events/redisstream"
	"github.com/ivaldibuild/ivaldi/pkg/kms"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

// wireBrokering loads the key-encryption key brokered Secret Stores'
// minting credentials are kept with, when the installation has one. Without
// it, no store can be in brokered mode.
func (a *app) wireBrokering(cfg *config.Config) error {
	enc := cfg.Encryption
	switch {
	case enc.Provider != config.EncryptionLocal:
		return fmt.Errorf("encryption.provider %s is not supported yet; use local with encryption.local_key_file or encryption.local_key", enc.Provider)
	}
	localKey, err := enc.LocalKeySecret()
	if err != nil {
		return err
	}
	if localKey == "" {
		return nil
	}
	kek, err := kms.ParseLocal([]byte(localKey.Reveal()))
	if err != nil {
		return fmt.Errorf("encryption.local_key: %w", err)
	}
	repo := credentialspg.NewSecretStoreCredentialRepository(a.db)
	if a.keeper, err = credentials.NewCredentialKeeper(kek, repo, repo); err != nil {
		return err
	}
	a.broker = brokers.New()
	return nil
}

// wireWorkerPoolKeys serves the keys a Worker Pool's workers read from Secret
// Stores, and grants the workers access to those stores. It needs delivery's
// store lookup and the workers' inbox.
func (a *app) wireWorkerPoolKeys(pools runner.WorkerPoolRepository, keys runner.WorkerPoolKeyRepository) error {
	stores, err := workergrants.NewKeyStores(a.stores)
	if err != nil {
		return err
	}
	a.services.workerPoolKeys, err = poolkeys.NewService(keys, pools, stores, a.authz, change.Writer{Tx: a.tx, Outbox: a.outbox, Audit: a.audit})
	if err != nil {
		return err
	}
	a.services.workerGrants, err = workergrants.NewService(workergrants.Deps{
		Workers:  a.services.runnerInbox,
		Keys:     keys,
		Stores:   a.stores,
		Brokered: credentialspg.NewSecretStoreRepository(a.db),
		Grants:   credentialspg.NewWorkerGrantRepository(a.db),
		Issuer:   a.federation,
		Broker:   a.broker,
		Keeper:   a.keeper,
		Tx:       a.tx,
		Audit:    a.audit,
	})
	return err
}

// wireRevocation revokes brokered grants when their Deployment leaves
// applying: a consumer reads the outbox stream with its own group. It runs
// only where stores can be brokered.
func (a *app) wireRevocation(cfg *config.Config, logger logging.Logger) error {
	if a.keeper == nil {
		return nil
	}
	handler, err := revocation.NewHandler(
		revocation.WithGrantRepo(credentialspg.NewSecretStoreGrantRepository(a.db)),
		revocation.WithStoreRepo(credentialspg.NewSecretStoreRepository(a.db)),
		revocation.WithBroker(a.broker, a.keeper),
		revocation.WithTransactor(a.tx),
		revocation.WithAuditRecorder(a.audit),
		revocation.WithLogger(logger),
	)
	if err != nil {
		return err
	}
	var router events.Router
	handler.Register(&router)
	name, err := consumerName(cfg)
	if err != nil {
		return err
	}
	rev := cfg.SecretStores.Revocation
	a.revocationEvents, err = redisstream.NewConsumer(redisstream.ConsumerConfig{
		Client:           a.redis,
		Stream:           cfg.Outbox.Stream,
		Group:            rev.ConsumerGroup,
		Consumer:         name,
		Handler:          &router,
		Batch:            100,
		Concurrency:      rev.Concurrency,
		BlockTimeout:     cfg.Events.BlockTimeout,
		ClaimIdleTimeout: cfg.Events.ClaimIdleTimeout,
		MaxDeliveries:    cfg.Events.MaxDeliveries,
		DeadLetterStream: rev.DeadLetterStream,
		Logger:           logger,
	})
	if err != nil {
		return fmt.Errorf("secret store revocation consumer: %w", err)
	}
	return nil
}

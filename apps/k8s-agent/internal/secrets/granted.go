package secrets

import (
	"context"
	"errors"

	"github.com/ivaldibuild/ivaldi/pkg/secretstore"

	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-k8s-agent/internal/deploy"
)

// grantedStore opens a store with what the control plane granted for the
// Deployment: a JWT to exchange at the store, or a credential it minted.
func (r *resolver) grantedStore(ctx context.Context, s apiclient.StoreSettings, open opening) (secretstore.Store, error) {
	opener := secretstore.Opener{
		Addresses: r.cfg.Addresses,
		// CloudTrail records the reads under this name.
		SessionName: "ivaldi-" + open.deploymentID,
		Mask:        open.mask,
	}
	store, err := opener.Open(ctx, storeSettings(s), open.grant)
	if address, ok := errors.AsType[*secretstore.AddressError](err); ok {
		return nil, r.addressNotListed(s.Id, address.Kind, address.Address)
	}
	if err != nil {
		return nil, &deploy.Failure{Reason: err.Error()}
	}
	return store, nil
}

// addressNotListed refuses a store whose address the operator did not list.
func (r *resolver) addressNotListed(storeID string, kind secretstore.Kind, address string) error {
	return deploy.Failf("secret store %s is a %s store at %s, which this agent is not set up to log in to; its operator lists the addresses it may use in the chart's secrets.addresses",
		storeID, kind, address)
}

// storeGrant is what the control plane granted, as the opener takes it.
func storeGrant(g apiclient.GrantView) secretstore.Grant {
	out := secretstore.Grant{JWT: deref(g.Jwt)}
	if c := g.Credential; c != nil {
		out.Credential = &secretstore.Credential{
			Token:           deref(c.Token),
			AccessKeyID:     deref(c.AccessKeyId),
			SecretAccessKey: deref(c.SecretAccessKey),
			SessionToken:    deref(c.SessionToken),
		}
	}
	return out
}

// storeSettings is a store's settings, as the opener takes them.
func storeSettings(s apiclient.StoreSettings) secretstore.StoreSettings {
	out := secretstore.StoreSettings{
		ID:   s.Id,
		Kind: secretstore.Kind(s.Kind),
		Access: secretstore.StoreAccess{
			Mode:       secretstore.StoreAccessMode(s.Access.Mode),
			Method:     secretstore.StoreAuthMethod(method(s.Access)),
			RoleARN:    deref(s.Access.RoleArn),
			Role:       deref(s.Access.Role),
			AuthMount:  deref(s.Access.AuthMount),
			Credential: deref(s.Access.Credential),
			IdentityID: deref(s.Access.IdentityId),
		},
	}
	if s.Aws != nil {
		out.AWS = &secretstore.AWSStore{Region: s.Aws.Region}
	}
	if v := s.Vault; v != nil {
		out.Vault = &secretstore.VaultStore{Address: v.Address, Mount: v.Mount, Namespace: deref(v.Namespace)}
	}
	if d := s.Doppler; d != nil {
		out.Doppler = &secretstore.DopplerStore{Project: deref(d.Project), Config: deref(d.Config)}
	}
	if i := s.Infisical; i != nil {
		out.Infisical = &secretstore.InfisicalStore{
			SiteURL: i.SiteUrl, ProjectID: i.ProjectId, Environment: i.Environment, SecretPath: i.SecretPath,
		}
	}
	return out
}

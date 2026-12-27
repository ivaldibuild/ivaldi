package credentials

import "context"

// Mint mints a credential for reader's secrets at paths in a brokered store,
// with the minting credential that keeper keeps for it. It also returns what
// revokes the minted credential.
func Mint(ctx context.Context, broker Broker, keeper CredentialKeeper, store *SecretStore, reader Reader, paths []string) (Minted, RevokeRequest, error) {
	var minting MintingCredential
	if store.NeedsCredential() {
		var err error
		if minting, err = keeper.Get(ctx, store); err != nil {
			return Minted{}, RevokeRequest{}, err
		}
	}
	m, err := broker.Mint(ctx, MintRequest{Store: store, Credential: minting, Reader: reader, Paths: paths})
	if err != nil {
		return Minted{}, RevokeRequest{}, err
	}
	return m, RevokeRequest{Store: store, Credential: minting, ProviderID: m.ProviderID}, nil
}

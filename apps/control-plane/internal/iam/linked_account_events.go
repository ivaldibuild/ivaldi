package iam

// Events a LinkedAccount records. It does not change once made; it is
// disconnected and connected again.

// LinkedAccountConnected is recorded when a User links their account at a
// provider.
type LinkedAccountConnected struct {
	LinkedAccount LinkedAccountSnapshot `json:"linked_account"`
}

// LinkedAccountDisconnected is recorded when a User unlinks it. It carries
// the link as it was.
type LinkedAccountDisconnected struct {
	LinkedAccount LinkedAccountSnapshot `json:"linked_account"`
}

func (LinkedAccountConnected) EventName() string    { return "iam.v1.linked_account.connected" }
func (LinkedAccountDisconnected) EventName() string { return "iam.v1.linked_account.disconnected" }

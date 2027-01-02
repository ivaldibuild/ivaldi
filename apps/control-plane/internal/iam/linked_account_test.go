package iam

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/ivaldibuild/ivaldi/pkg/id"
)

func lacProps() NewLinkedAccountProps {
	return NewLinkedAccountProps{
		OrganizationID: id.New("org"),
		PrincipalID:    id.New("prn"),
		Provider:       LinkedAccountGitHub,
		Host:           "https://github.com",
		ExternalUserID: "583231",
		Username:       "ada",
	}
}

func TestNewLinkedAccountRefuses(t *testing.T) {
	for name, change := range map[string]func(*NewLinkedAccountProps){
		"no organization":     func(p *NewLinkedAccountProps) { p.OrganizationID = "" },
		"no user":             func(p *NewLinkedAccountProps) { p.PrincipalID = "" },
		"an unknown provider": func(p *NewLinkedAccountProps) { p.Provider = "gitlab" },
		"no host":             func(p *NewLinkedAccountProps) { p.Host = "" },
		"no external user":    func(p *NewLinkedAccountProps) { p.ExternalUserID = "" },
		"no username":         func(p *NewLinkedAccountProps) { p.Username = "" },
	} {
		t.Run(name, func(t *testing.T) {
			props := lacProps()
			change(&props)
			_, err := NewLinkedAccount(props, nil)
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}
}

func TestProviderHost(t *testing.T) {
	for address, want := range map[string]string{
		"https://github.com":           "github.com",
		"github.com":                   "github.com",
		"https://GHE.example.com/":     "ghe.example.com",
		"https://ghe.example.com:8443": "ghe.example.com:8443",
	} {
		assert.Equal(t, want, ProviderHost(address), address)
	}
}

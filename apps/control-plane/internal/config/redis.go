package config

import (
	"errors"
	"fmt"

	"github.com/ivaldibuild/ivaldi/pkg/redisconn"
)

// Password returns the Redis ACL password from its value or file, or "" when
// none is configured.
func (r Redis) Password() (Secret, error) {
	return resolveSecret("redis.password", r.PasswordValue, r.PasswordFile)
}

// CA returns the CA Redis verifies the server with, from its value or file.
func (r Redis) CA() (Secret, error) {
	return resolveSecret("redis.ca", r.CACertificate, r.CAFile)
}

// ClientConfig builds the connection settings, resolving a connection URL or
// the individual fields, but never both.
func (r Redis) ClientConfig() (redisconn.Config, error) {
	if r.URL != "" {
		if r.Address != "" && r.Address != "localhost:6379" {
			return redisconn.Config{}, errors.New("redis: set either url or address, not both")
		}
		if r.Username != "" || r.PasswordValue != "" || r.PasswordFile != "" || r.Database != 0 || r.TLS {
			return redisconn.Config{}, errors.New("redis: set either url or address, username, password, database, and tls, not both")
		}
		parsed, err := redisconn.ParseURL(r.URL.Reveal())
		if err != nil {
			return redisconn.Config{}, err
		}
		ca, err := r.CA()
		if err != nil {
			return redisconn.Config{}, err
		}
		return redisconn.Config{
			Address:     parsed.Address,
			Username:    parsed.Username,
			Password:    parsed.Password,
			Database:    parsed.Database,
			TLS:         parsed.TLS,
			CAFile:      r.CAFile,
			CAPEM:       []byte(ca.Reveal()),
			DialTimeout: r.DialTimeout,
		}, nil
	}
	password, err := r.Password()
	if err != nil {
		return redisconn.Config{}, err
	}
	ca, err := r.CA()
	if err != nil {
		return redisconn.Config{}, err
	}
	return redisconn.Config{
		Address:     r.Address,
		Username:    r.Username,
		Password:    password.Reveal(),
		Database:    r.Database,
		TLS:         r.TLS,
		CAFile:      r.CAFile,
		CAPEM:       []byte(ca.Reveal()),
		DialTimeout: r.DialTimeout,
	}, nil
}

// ValidateClient checks the Redis settings.
func (r Redis) ValidateClient() error {
	if r.URL == "" && r.Address == "" {
		return fmt.Errorf("redis.address is required")
	}
	_, err := r.ClientConfig()
	return err
}

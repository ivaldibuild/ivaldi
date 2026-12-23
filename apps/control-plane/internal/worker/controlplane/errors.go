package controlplane

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// StatusError is a response other than success.
type StatusError struct {
	Status int
	// Detail is the control plane's explanation, when it gave one.
	Detail string
	// FromControlPlane tells the control plane's own refusals from those of a
	// proxy in between or a wrong URL: the control plane answers errors as
	// problem documents.
	FromControlPlane bool
}

func (e *StatusError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("the control plane's address returned HTTP %d", e.Status)
	}
	return fmt.Sprintf("the control plane returned HTTP %d: %s", e.Status, e.Detail)
}

// Refused reports whether the control plane itself turned the request down
// for good, so repeating it cannot succeed.
func Refused(err error) bool {
	var status *StatusError
	return errors.As(err, &status) && status.FromControlPlane &&
		status.Status >= 400 && status.Status < 500 &&
		status.Status != http.StatusRequestTimeout && status.Status != http.StatusTooManyRequests
}

// HasStatus reports whether the control plane itself answered with status.
func HasStatus(err error, status int) bool {
	var e *StatusError
	return errors.As(err, &e) && e.FromControlPlane && e.Status == status
}

// IsProblem reports whether resp carries a problem document, as every error
// from the control plane does.
func IsProblem(resp *http.Response) bool {
	return strings.HasPrefix(resp.Header.Get("Content-Type"), "application/problem+json")
}

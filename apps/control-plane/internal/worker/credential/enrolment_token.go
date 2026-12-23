package credential

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

type enrolmentToken struct{ value, file string }

// NewEnrolmentTokens reads the token from file at each call, when one is
// given, so a new token needs no restart. Otherwise it returns value.
func NewEnrolmentTokens(value, file string) EnrolmentTokens {
	return enrolmentToken{value: value, file: file}
}

func (t enrolmentToken) Token() (string, error) {
	if t.file == "" {
		return strings.TrimSpace(t.value), nil
	}
	raw, err := os.ReadFile(t.file)
	if errors.Is(err, fs.ErrNotExist) {
		// An enrolled worker needs no token, and one that waits may get it later.
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the enrolment token file: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}

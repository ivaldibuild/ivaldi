package postgres

import (
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/workitem"
	"github.com/ivaldibuild/ivaldi/pkg/database"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

func translate(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return workitem.ErrNotFound
	}
	if _, ok := database.UniqueViolation(err); ok {
		return fmt.Errorf("%w: %w", workitem.ErrConflict, err)
	}
	if _, ok := database.ForeignKeyViolation(err); ok {
		return fmt.Errorf("%w: %w", workitem.ErrNotFound, err)
	}
	if _, ok := database.CheckViolation(err); ok || errors.Is(err, pagination.ErrInvalidQuery) {
		return fmt.Errorf("%w: %w", workitem.ErrInvalid, err)
	}
	return err
}

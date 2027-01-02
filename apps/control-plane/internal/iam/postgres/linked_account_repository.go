package postgres

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/iam"
	"github.com/ivaldibuild/ivaldi/pkg/database"
)

type linkedAccountRepository struct {
	db     *gorm.DB
	mapper *linkedAccountMapper
}

// NewLinkedAccountRepository returns the PostgreSQL LinkedAccountRepository.
// It uses the transaction carried by the context when there is one.
func NewLinkedAccountRepository(db *gorm.DB) iam.LinkedAccountRepository {
	return &linkedAccountRepository{db: db, mapper: newLinkedAccountMapper()}
}

func (r *linkedAccountRepository) GetForUpdate(ctx context.Context, organizationID, linkedAccountID string) (*iam.LinkedAccount, error) {
	return r.take(database.Conn(ctx, r.db).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Where("organization_id = ? AND id = ?", organizationID, linkedAccountID))
}

func (r *linkedAccountRepository) GetByExternalUser(ctx context.Context, organizationID string, provider iam.LinkedAccountProvider, host, externalUserID string) (*iam.LinkedAccount, error) {
	return r.take(database.Conn(ctx, r.db).
		Where("organization_id = ? AND provider = ? AND host = ? AND external_user_id = ?",
			organizationID, string(provider), host, externalUserID))
}

func (r *linkedAccountRepository) take(query *gorm.DB) (*iam.LinkedAccount, error) {
	var entity linkedAccountEntity
	if err := query.Take(&entity).Error; err != nil {
		return nil, translate(err)
	}
	return r.mapper.ToDomain(&entity)
}

func (r *linkedAccountRepository) ListByPrincipal(ctx context.Context, organizationID, principalID string) ([]*iam.LinkedAccount, error) {
	var entities []linkedAccountEntity
	err := database.Conn(ctx, r.db).
		Where("organization_id = ? AND principal_id = ?", organizationID, principalID).
		Order("provider, host").Find(&entities).Error
	if err != nil {
		return nil, translate(err)
	}
	out := make([]*iam.LinkedAccount, len(entities))
	for i := range entities {
		if out[i], err = r.mapper.ToDomain(&entities[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Write inserts the link. An account another User links, or a second one for
// the User on the same host, fails with ErrAlreadyExists.
func (r *linkedAccountRepository) Write(ctx context.Context, l *iam.LinkedAccount) error {
	return translate(database.Conn(ctx, r.db).Create(r.mapper.ToPersistence(l)).Error)
}

func (r *linkedAccountRepository) Delete(ctx context.Context, l *iam.LinkedAccount) error {
	return translate(database.Conn(ctx, r.db).
		Where("organization_id = ? AND id = ?", l.OrganizationID(), l.ID()).
		Delete(&linkedAccountEntity{}).Error)
}

package repository

import (
	"strings"
	"time"

	"pemira-backend/internal/domain"

	"gorm.io/gorm"
)

// AdminRepository mengelola data akun panitia/admin pada tabel admin_users.
type AdminRepository interface {
	FindByUsernameOrEmail(identifier string) (*domain.AdminUser, error)
	FindByID(id string) (*domain.AdminUser, error)
	Create(user *domain.AdminUser) error
	UpdateLastLogin(id string, at time.Time) error
}

type adminRepository struct {
	db *gorm.DB
}

// NewAdminRepository membuat instance AdminRepository berbasis GORM.
func NewAdminRepository(db *gorm.DB) AdminRepository {
	return &adminRepository{db: db}
}

func (r *adminRepository) FindByUsernameOrEmail(identifier string) (*domain.AdminUser, error) {
	normalized := strings.ToLower(strings.TrimSpace(identifier))
	var user domain.AdminUser
	err := r.db.Where("LOWER(username) = ? OR LOWER(email) = ?", normalized, normalized).First(&user).Error
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *adminRepository) FindByID(id string) (*domain.AdminUser, error) {
	var user domain.AdminUser
	err := r.db.Where("id = ?", id).First(&user).Error
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (r *adminRepository) Create(user *domain.AdminUser) error {
	user.Username = strings.ToLower(strings.TrimSpace(user.Username))
	user.Email = strings.ToLower(strings.TrimSpace(user.Email))
	user.Role = strings.ToLower(strings.TrimSpace(user.Role))
	return r.db.Create(user).Error
}

func (r *adminRepository) UpdateLastLogin(id string, at time.Time) error {
	return r.db.Model(&domain.AdminUser{}).Where("id = ?", id).Update("last_login_at", at).Error
}

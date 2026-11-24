package repository

import (
	"pemira-backend/internal/domain"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type VoterRepository interface {
	FindByEmail(email string) (*domain.Voter, error)
	FindByID(id string) (*domain.Voter, error)
	FindByNIM(nim string) (*domain.Voter, error)
	Create(voter *domain.Voter) error
	BatchCreate(voters []domain.Voter) (int64, error)
	Update(voter *domain.Voter) error
	Delete(id string) error
	AtomicMarkVoted(tx *gorm.DB, voterID string, receiptHash string) (bool, error)
	ReceiptHashExists(receiptHash string) (bool, error)
	GetTurnoutStats() (total int64, voted int64, err error)
	UpdateNotifyStatus(voterID string, status string, notifiedAt *time.Time) error
	FindUnnotifiedVoters(limit int) ([]domain.Voter, error)
	GetNotifyStats() (total, pending, queued, sent, failed int64, err error)
	FindAll(offset, limit int, search, status string) ([]domain.Voter, int64, error)
}

type voterRepository struct {
	db *gorm.DB
}

func NewVoterRepository(db *gorm.DB) VoterRepository {
	return &voterRepository{db: db}
}

func (r *voterRepository) FindByEmail(email string) (*domain.Voter, error) {
	var voter domain.Voter
	err := r.db.Where("email = ?", email).First(&voter).Error
	if err != nil {
		return nil, err
	}
	return &voter, nil
}

func (r *voterRepository) FindByID(id string) (*domain.Voter, error) {
	var voter domain.Voter
	err := r.db.Where("id = ?", id).First(&voter).Error
	if err != nil {
		return nil, err
	}
	return &voter, nil
}

func (r *voterRepository) FindByNIM(nim string) (*domain.Voter, error) {
	var voter domain.Voter
	err := r.db.Where("nim = ?", nim).First(&voter).Error
	if err != nil {
		return nil, err
	}
	return &voter, nil
}

func (r *voterRepository) Create(voter *domain.Voter) error {
	return r.db.Create(voter).Error
}

func (r *voterRepository) BatchCreate(voters []domain.Voter) (int64, error) {
	if len(voters) == 0 {
		return 0, nil
	}
	res := r.db.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(voters, 500)
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}

func (r *voterRepository) Update(voter *domain.Voter) error {
	return r.db.Save(voter).Error
}

func (r *voterRepository) Delete(id string) error {
	return r.db.Where("id = ?", id).Delete(&domain.Voter{}).Error
}

// AtomicMarkVoted mengeksekusi conditional update langsung di SQL:
// UPDATE voters SET has_voted = TRUE, voted_at = NOW(), receipt_hash = ? WHERE id = ? AND has_voted = FALSE;
// Mengembalikan true jika baris terupdate (1), false jika sudah pernah memilih (0).
func (r *voterRepository) AtomicMarkVoted(tx *gorm.DB, voterID string, receiptHash string) (bool, error) {
	now := time.Now()
	votedAt := now.Truncate(time.Minute)
	res := tx.Model(&domain.Voter{}).
		Where("id = ? AND has_voted = ?", voterID, false).
		Updates(map[string]interface{}{
			"has_voted":    true,
			"voted_at":     votedAt,
			"receipt_hash": receiptHash,
			"updated_at":   now,
		})

	if res.Error != nil {
		return false, res.Error
	}

	return res.RowsAffected > 0, nil
}

func (r *voterRepository) ReceiptHashExists(receiptHash string) (bool, error) {
	var count int64
	if err := r.db.Model(&domain.Voter{}).
		Where("receipt_hash = ?", receiptHash).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count == 1, nil
}

func (r *voterRepository) GetTurnoutStats() (total int64, voted int64, err error) {
	if err = r.db.Model(&domain.Voter{}).Count(&total).Error; err != nil {
		return 0, 0, err
	}
	if err = r.db.Model(&domain.Voter{}).Where("has_voted = ?", true).Count(&voted).Error; err != nil {
		return 0, 0, err
	}
	return total, voted, nil
}

func (r *voterRepository) UpdateNotifyStatus(voterID string, status string, notifiedAt *time.Time) error {
	updates := map[string]interface{}{
		"notify_status": status,
		"updated_at":    time.Now(),
	}
	if notifiedAt != nil {
		updates["notified_at"] = notifiedAt
	}
	return r.db.Model(&domain.Voter{}).Where("id = ?", voterID).Updates(updates).Error
}

func (r *voterRepository) FindUnnotifiedVoters(limit int) ([]domain.Voter, error) {
	var voters []domain.Voter
	query := r.db.Where("notify_status IN ?", []string{"pending", "failed"}).Order("created_at ASC")
	if limit > 0 {
		query = query.Limit(limit)
	}
	err := query.Find(&voters).Error
	return voters, err
}

func (r *voterRepository) GetNotifyStats() (total, pending, queued, sent, failed int64, err error) {
	if err = r.db.Model(&domain.Voter{}).Count(&total).Error; err != nil {
		return 0, 0, 0, 0, 0, err
	}
	_ = r.db.Model(&domain.Voter{}).Where("notify_status = ?", "pending").Count(&pending).Error
	_ = r.db.Model(&domain.Voter{}).Where("notify_status = ?", "queued").Count(&queued).Error
	_ = r.db.Model(&domain.Voter{}).Where("notify_status = ?", "sent").Count(&sent).Error
	_ = r.db.Model(&domain.Voter{}).Where("notify_status = ?", "failed").Count(&failed).Error
	return total, pending, queued, sent, failed, nil
}

func (r *voterRepository) FindAll(offset, limit int, search, status string) ([]domain.Voter, int64, error) {
	var voters []domain.Voter
	var count int64

	query := r.db.Model(&domain.Voter{})

	if search != "" {
		s := "%" + strings.ToLower(search) + "%"
		query = query.Where("LOWER(nim) LIKE ? OR LOWER(full_name) LIKE ? OR LOWER(email) LIKE ? OR LOWER(faculty) LIKE ? OR LOWER(major) LIKE ?", s, s, s, s, s)
	}

	switch status {
	case "VOTED":
		query = query.Where("has_voted = ?", true)
	case "NOT_VOTED":
		query = query.Where("has_voted = ?", false)
	case "SENT":
		query = query.Where("notify_status = ?", "sent")
	case "PENDING":
		query = query.Where("notify_status = ?", "pending")
	case "FAILED":
		query = query.Where("notify_status = ?", "failed")
	case "QUEUED":
		query = query.Where("notify_status = ?", "queued")
	}

	if err := query.Count(&count).Error; err != nil {
		return nil, 0, err
	}

	if limit > 0 {
		query = query.Offset(offset).Limit(limit)
	}

	if err := query.Order("created_at DESC").Find(&voters).Error; err != nil {
		return nil, 0, err
	}

	return voters, count, nil
}

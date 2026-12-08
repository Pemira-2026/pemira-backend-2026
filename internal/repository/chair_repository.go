package repository

import (
	"pemira-backend/internal/domain"

	"gorm.io/gorm"
)

type ChairRepository interface {
	FindAllActive() ([]domain.Chair, error)
	// FindEligibleForMajor mengembalikan kursi yang berhak dipilih oleh pemilih.
	// Parameter extraScopes dipakai untuk menangani tingkat "jurusan" kedua:
	// pada DPT PNJ, kolom `faculty` memuat nama jurusan/departemen (mis.
	// "Teknik Informatika dan Komputer") sedangkan kolom `major` memuat program
	// studi (mis. "Teknik Multimedia Digital"). Scope kursi pada tabel `chairs`
	// memakai nama jurusan/departemen, sehingga kedua nilai harus dicocokkan.
	FindEligibleForMajor(major string, extraScopes ...string) ([]domain.Chair, error)
	FindCandidateGroupByID(id string) (*domain.CandidateGroup, error)
}

type chairRepository struct {
	db *gorm.DB
}

func NewChairRepository(db *gorm.DB) ChairRepository {
	return &chairRepository{db: db}
}

func (r *chairRepository) FindAllActive() ([]domain.Chair, error) {
	var chairs []domain.Chair
	err := r.db.Preload("Candidates", func(db *gorm.DB) *gorm.DB {
		return db.Order("candidate_groups.ballot_number ASC")
	}).Where("is_active = ?", true).Order("id ASC").Find(&chairs).Error
	return chairs, err
}

func (r *chairRepository) FindEligibleForMajor(major string, extraScopes ...string) ([]domain.Chair, error) {
	scopes := []string{"ALL"}
	seen := map[string]bool{"ALL": true}
	addScope := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			scopes = append(scopes, s)
		}
	}
	addScope(major)
	for _, s := range extraScopes {
		addScope(s)
	}

	var chairs []domain.Chair
	err := r.db.Preload("Candidates", func(db *gorm.DB) *gorm.DB {
		return db.Order("candidate_groups.ballot_number ASC")
	}).Where("is_active = ? AND scope IN ?", true, scopes).
		Order("id ASC").Find(&chairs).Error
	return chairs, err
}

func (r *chairRepository) FindCandidateGroupByID(id string) (*domain.CandidateGroup, error) {
	var cg domain.CandidateGroup
	err := r.db.Where("id = ?", id).First(&cg).Error
	if err != nil {
		return nil, err
	}
	return &cg, nil
}

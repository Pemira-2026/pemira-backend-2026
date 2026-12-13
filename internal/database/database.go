package database

import (
	"context"
	"fmt"
	"log"
	"pemira-backend/internal/config"
	"pemira-backend/internal/domain"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Connect menginisialisasi koneksi basis data dengan connection pool dan verifikasi ping
func Connect(cfg *config.Config) (*gorm.DB, error) {
	var dialector gorm.Dialector

	if cfg.DatabaseURL != "" {
		dialector = postgres.Open(cfg.DatabaseURL)
	} else {
		switch cfg.DBDriver {
		case "sqlite":
			dbPath := cfg.DBName
			if dbPath == "" {
				dbPath = ":memory:"
			}
			dialector = sqlite.Open(dbPath)
		case "mysql":
			dsn := fmt.Sprintf("%s:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=True&loc=Local",
				cfg.DBUser, cfg.DBPassword, cfg.DBHost, cfg.DBPort, cfg.DBName,
			)
			dialector = mysql.Open(dsn)
		default: // "postgres"
			dsn := fmt.Sprintf("host=%s user=%s password=%s dbname=%s port=%s sslmode=%s TimeZone=Asia/Jakarta",
				cfg.DBHost, cfg.DBUser, cfg.DBPassword, cfg.DBName, cfg.DBPort, cfg.DBSSLMode,
			)
			dialector = postgres.Open(dsn)
		}
	}

	logMode := logger.Warn
	if cfg.ServerEnv == "development" {
		logMode = logger.Info
	}

	gormConfig := &gorm.Config{
		Logger: logger.Default.LogMode(logMode),
	}

	db, err := gorm.Open(dialector, gormConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to open database connection (%s): %w", cfg.DBDriver, err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve sql.DB instance: %w", err)
	}

	// Verifikasi koneksi secara nyata dengan ping (timeout 5 detik)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("database ping verification failed (unable to reach database host): %w", err)
	}

	// Performance & Concurrency Connection Pooling Tuning
	sqlDB.SetMaxOpenConns(cfg.DBMaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.DBMaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.DBConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(10 * time.Minute)

	log.Printf("Connected successfully to %s database with pool (MaxOpen: %d, MaxIdle: %d, MaxLifetime: %v)",
		cfg.DBDriver, cfg.DBMaxOpenConns, cfg.DBMaxIdleConns, cfg.DBConnMaxLifetime,
	)

	return db, nil
}

// AutoMigrate membuat skema tabel relasional secara aman
func AutoMigrate(db *gorm.DB) error {
	log.Println("Running AutoMigration for Zero-Linkability E-Voting Schema...")
	return db.AutoMigrate(
		&domain.Voter{},
		&domain.Chair{},
		&domain.CandidateGroup{},
		&domain.Ballot{},
		&domain.ReceiptCommitment{},
		&domain.ElectionConfig{},
		&domain.AuditLog{},
		&domain.AdminUser{},
	)
}

// RunMigrations mengelola eksekusi migrasi skema berdasarkan konfigurasi
func RunMigrations(db *gorm.DB, cfg *config.Config) error {
	if cfg.DBAutoMigrate {
		log.Printf("Executing AutoMigrate (DB_AUTO_MIGRATE=true)...")
		if err := AutoMigrate(db); err != nil {
			return fmt.Errorf("automigration failed: %w", err)
		}
		log.Println("Database AutoMigration completed successfully.")
		return nil
	}

	// Pada mode production tanpa AutoMigrate, verifikasi tabel-tabel utama sudah ada
	log.Println("AutoMigration is disabled. Verifying required database schema tables...")
	requiredTables := []string{"voters", "chairs", "candidate_groups", "ballots", "receipt_commitments", "election_configs", "audit_logs", "admin_users"}
	for _, tbl := range requiredTables {
		if !db.Migrator().HasTable(tbl) {
			return fmt.Errorf("required table '%s' is missing from database. Please apply SQL migrations before starting", tbl)
		}
	}
	log.Println("Database schema verification passed: all required tables exist.")
	return nil
}

// SeedInitialData menginisialisasi kursi pemilihan & konfigurasi awal pemilu
// PENTING: Seed HANYA dijalankan pada environment 'development' dan jika SEED_DEV_DATA aktif
func SeedInitialData(db *gorm.DB, cfg *config.Config) {
	if cfg.ServerEnv != "development" {
		log.Printf("Seeding skipped: current environment is '%s' (seeding is strictly prohibited in non-development environments)", cfg.ServerEnv)
		return
	}

	if !cfg.SeedDevData {
		log.Println("Seeding skipped: SEED_DEV_DATA is set to false.")
		return
	}

	log.Println("Executing initial development data seeding...")

	// 1. Seed Chairs
	var count int64
	db.Model(&domain.Chair{}).Count(&count)
	if count == 0 {
		log.Println("Seeding default election chairs...")
		chairs := []domain.Chair{
			// Tampil-saja (tanpa pemilihan): visi-misi saja.
			{Name: "Presiden & Wakil Presiden Mahasiswa (BEM)", Scope: "ALL", MaxSelection: 1, IsActive: true, IsVotable: false},
			{Name: "Dewan Perwakilan Mahasiswa (MPM) Independent", Scope: "ALL", MaxSelection: 1, IsActive: true, IsVotable: false},
			// Dipilih: Kahim & MPM Distrik per program studi.
			{Name: "Ketua Himpunan Mahasiswa Jurusan TIK", Scope: "Teknik Informatika dan Komputer", MaxSelection: 1, IsActive: true, IsVotable: true},
			{Name: "Ketua Himpunan Program Studi Teknik Informatika", Scope: "Teknik Informatika", MaxSelection: 1, IsActive: true, IsVotable: true},
			{Name: "Ketua Himpunan Program Studi Teknik Multimedia Digital", Scope: "Teknik Multimedia Digital", MaxSelection: 1, IsActive: true, IsVotable: true},
			{Name: "Ketua Himpunan Program Studi Teknik Multimedia dan Jaringan", Scope: "Teknik Multimedia dan Jaringan", MaxSelection: 1, IsActive: true, IsVotable: true},
			{Name: "MPM Distrik Teknik Informatika dan Komputer", Scope: "Teknik Informatika dan Komputer", MaxSelection: 1, IsActive: true, IsVotable: true},
			{Name: "MPM Distrik Teknik Informatika", Scope: "Teknik Informatika", MaxSelection: 1, IsActive: true, IsVotable: true},
			{Name: "MPM Distrik Teknik Multimedia Digital", Scope: "Teknik Multimedia Digital", MaxSelection: 1, IsActive: true, IsVotable: true},
			{Name: "MPM Distrik Teknik Multimedia dan Jaringan", Scope: "Teknik Multimedia dan Jaringan", MaxSelection: 1, IsActive: true, IsVotable: true},
		}
		if err := db.Create(&chairs).Error; err != nil {
			log.Printf("WARNING: Failed to seed chairs: %v", err)
		}
	}

	// 2. Seed Election Config (Window Pemilihan)
	var cfgCount int64
	db.Model(&domain.ElectionConfig{}).Count(&cfgCount)
	if cfgCount == 0 {
		log.Println("Seeding default election schedule window...")
		now := time.Now()
		config := domain.ElectionConfig{
			Title:             "Pemilihan Umum Raya Mahasiswa 2026",
			StartTime:         now.Add(-2 * time.Hour), // Aktif
			EndTime:           now.Add(24 * time.Hour),
			IsEmergencyPaused: false,
		}
		if err := db.Create(&config).Error; err != nil {
			log.Printf("WARNING: Failed to seed election config: %v", err)
		}
	}

	// 3. Seed Candidates jika belum ada
	var candCount int64
	db.Model(&domain.CandidateGroup{}).Count(&candCount)
	if candCount == 0 {
		log.Println("Seeding default election candidates...")
		var allChairs []domain.Chair
		if err := db.Find(&allChairs).Error; err != nil {
			log.Printf("ERROR: Failed to load chairs for seeding candidates: %v", err)
			return
		}
		if len(allChairs) == 0 {
			log.Println("WARNING: No chairs found in database. Skipping candidate seeding.")
			return
		}
		chairMap := make(map[string]uint)
		for _, c := range allChairs {
			chairMap[c.Name] = c.ID
		}

		// Paslon contoh: kursi tampil-saja diberi 2 paslon, kursi yang dipilih 1 paslon
		// sehingga kotak kosong dibuat otomatis oleh EnsureBlankCandidates.
		candidates := []domain.CandidateGroup{}
		for _, chair := range allChairs {
			paslonCount := 1
			if !chair.IsVotable {
				paslonCount = 2
			}
			for n := 1; n <= paslonCount; n++ {
				candidates = append(candidates, domain.CandidateGroup{
					ID:           uuid.New().String(),
					ChairID:      chair.ID,
					BallotNumber: n,
					LeaderName:   fmt.Sprintf("Paslon %d - %s", n, chair.Name),
					Vision:       "Visi contoh data development.",
					Mission:      "Misi contoh data development.",
				})
			}
		}

		for _, cand := range candidates {
			if cand.ChairID != 0 {
				if err := db.Create(&cand).Error; err != nil {
					log.Printf("WARNING: Failed to create candidate for chair %d: %v", cand.ChairID, err)
				}
			}
		}
	}
}

// EnsureBlankCandidates menambahkan kandidat "Kotak Kosong" (nomor urut 0) pada
// setiap kursi yang dipilih tetapi hanya punya satu paslon. Aman dijalankan
// berulang (idempoten) dan dipanggil di semua environment, termasuk production.
func EnsureBlankCandidates(db *gorm.DB) {
	var chairs []domain.Chair
	if err := db.Preload("Candidates").
		Where("is_active = ? AND is_votable = ?", true, true).
		Find(&chairs).Error; err != nil {
		log.Printf("WARNING: Failed to load chairs for kotak kosong: %v", err)
		return
	}

	for _, chair := range chairs {
		realCandidates := 0
		hasBlank := false
		for _, cand := range chair.Candidates {
			if cand.BallotNumber == 0 {
				hasBlank = true
				continue
			}
			realCandidates++
		}
		if realCandidates != 1 || hasBlank {
			continue
		}
		blank := domain.CandidateGroup{
			ID:           uuid.New().String(),
			ChairID:      chair.ID,
			BallotNumber: 0,
			LeaderName:   "Kotak Kosong",
		}
		if err := db.Create(&blank).Error; err != nil {
			log.Printf("WARNING: Failed to create kotak kosong for chair %d: %v", chair.ID, err)
			continue
		}
		log.Printf("Kotak kosong ditambahkan otomatis untuk kursi %q (id %d)", chair.Name, chair.ID)
	}
}

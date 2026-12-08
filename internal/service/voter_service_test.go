package service

import (
	"strings"
	"testing"

	"pemira-backend/internal/config"
	"pemira-backend/internal/database"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTestDB(t *testing.T) (*gorm.DB, repository.VoterRepository) {
	cfg := &config.Config{
		ServerEnv:         "test",
		DBDriver:          "sqlite",
		DBName:            ":memory:",
		DBMaxOpenConns:    1,
		DBMaxIdleConns:    1,
		CampusEmailDomain: "stu.pnj.ac.id",
	}
	db, err := database.Connect(cfg)
	require.NoError(t, err)

	err = database.AutoMigrate(db)
	require.NoError(t, err)

	repo := repository.NewVoterRepository(db)
	return db, repo
}

func TestGenerateVoterEmail(t *testing.T) {
	email := GenerateVoterEmail("Muhammad Aurakha Ghazy Zackhary", "2407411069", "stu.pnj.ac.id")
	assert.Equal(t, "muhammad.aurakha.ghazy.zackhary.tik24@stu.pnj.ac.id", email)

	email2 := GenerateVoterEmail("Budi Santoso", "2301234567", "")
	assert.Equal(t, "budi.santoso.tik23@stu.pnj.ac.id", email2)

	// Uji coba 7 jurusan resmi kampus PNJ
	assert.Equal(t, "andi.wijaya.tm24@stu.pnj.ac.id", GenerateVoterEmail("Andi Wijaya", "2401111001", "stu.pnj.ac.id", "tm"))
	assert.Equal(t, "rina.astuti.ts23@stu.pnj.ac.id", GenerateVoterEmail("Rina Astuti", "2302111002", "stu.pnj.ac.id", "ts"))
	assert.Equal(t, "fajar.pratama.te24@stu.pnj.ac.id", GenerateVoterEmail("Fajar Pratama", "2403111003", "stu.pnj.ac.id", "te"))
	assert.Equal(t, "dina.safitri.ak24@stu.pnj.ac.id", GenerateVoterEmail("Dina Safitri", "2404111004", "stu.pnj.ac.id", "ak"))
	assert.Equal(t, "hendra.kurnia.an23@stu.pnj.ac.id", GenerateVoterEmail("Hendra Kurnia", "2305111005", "stu.pnj.ac.id", "an"))
	assert.Equal(t, "citra.lestari.tgp24@stu.pnj.ac.id", GenerateVoterEmail("Citra Lestari", "2406111006", "stu.pnj.ac.id", "tgp"))
	assert.Equal(t, "aurakha.ghazy.tik24@stu.pnj.ac.id", GenerateVoterEmail("Aurakha Ghazy", "2407411069", "stu.pnj.ac.id", "tik"))
}

func TestResolveDepartmentCode(t *testing.T) {
	tests := []struct {
		faculty  string
		major    string
		expected string
	}{
		{"Teknik Mesin", "D4 Rekayasa Pembangkit Energi", "tm"},
		{"TM", "Manufaktur", "tm"},
		{"Teknik Sipil", "Perancangan Jalan dan Jembatan", "ts"},
		{"TS", "Konstruksi Gedung", "ts"},
		{"Teknik Elektro", "Teknik Telekomunikasi", "te"},
		{"TE", "Teknik Listrik", "te"},
		{"Akuntansi", "Keuangan dan Perbankan", "ak"},
		{"AK", "Akutansi Keuangan", "ak"},
		{"Administrasi Niaga", "MICE", "an"},
		{"AN", "Administrasi Bisnis", "an"},
		{"Teknik Grafika dan Penerbitan", "Desain Grafis", "tgp"},
		{"TGP", "Penerbitan", "tgp"},
		{"Teknik Informatika dan Komputer", "Teknik Informatika", "tik"},
		{"TIK", "Rekayasa Keamanan Siber", "tik"},
		{"", "", "tik"},
	}

	for _, tt := range tests {
		code := ResolveDepartmentCode(tt.faculty, tt.major)
		assert.Equal(t, tt.expected, code, "input: %s / %s", tt.faculty, tt.major)
	}
}

func TestVoterService_CreateVoter(t *testing.T) {
	_, repo := setupTestDB(t)
	cfg := &config.Config{CampusEmailDomain: "kampus.ac.id"}
	svc := NewVoterService(cfg, repo, nil)

	req := CreateVoterRequest{
		NIM:        "2107411001",
		Name:       "Ahmad Fauzi",
		Email:      "ahmad.fauzi@kampus.ac.id",
		Faculty:    "Teknik Informatika",
		Major:      "Teknik Informatika",
		Generation: 2021,
	}

	voter, err := svc.CreateVoter(req)
	require.NoError(t, err)
	assert.NotEmpty(t, voter.ID)
	assert.Equal(t, "2107411001", voter.NIM)
	assert.Equal(t, "pending", voter.NotifyStatus)
	assert.False(t, voter.HasVoted)

	// Cek duplicate NIM
	_, err = svc.CreateVoter(req)
	assert.ErrorIs(t, err, ErrDuplicateNIM)

	// Cek duplicate Email
	req2 := req
	req2.NIM = "2107411002"
	_, err = svc.CreateVoter(req2)
	assert.ErrorIs(t, err, ErrDuplicateEmail)
}

func TestVoterService_BatchImportCSV(t *testing.T) {
	_, repo := setupTestDB(t)
	cfg := &config.Config{CampusEmailDomain: "kampus.ac.id"}
	svc := NewVoterService(cfg, repo, nil)

	csvContent := `nim,name,email,faculty,major,generation
2107411010,Budi Santoso,budi@kampus.ac.id,FTIK,Informatika,2021
2107411011,Siti Aminah,siti@kampus.ac.id,FTIK,Sistem Informasi,2022
`

	result, err := svc.BatchImportCSV(strings.NewReader(csvContent))
	require.NoError(t, err)
	assert.Equal(t, 2, result.TotalProcessed)
	assert.Equal(t, 2, result.Imported)
	assert.Equal(t, 0, result.Skipped)

	// Import ulang (harus diskip karena duplikat)
	result2, err := svc.BatchImportCSV(strings.NewReader(csvContent))
	require.NoError(t, err)
	assert.Equal(t, 2, result2.TotalProcessed)
	assert.Equal(t, 0, result2.Imported)
	assert.Equal(t, 2, result2.Skipped)
}

// TestVoterService_BatchImportCSV_HeaderKontrakDPT memastikan importer
// kompatibel dengan kontrak kolom berkas ekspor DPT yang dipakai TIK:
//
//	nim,name,email,faculty,major,generation,role
//
// Data di bawah ini sengaja dibuat fiktif (bukan data mahasiswa nyata)
// agar tidak ada data pribadi yang tersimpan di dalam repository.
func TestVoterService_BatchImportCSV_HeaderKontrakDPT(t *testing.T) {
	_, repo := setupTestDB(t)
	cfg := &config.Config{CampusEmailDomain: "stu.pnj.ac.id"}
	svc := NewVoterService(cfg, repo, nil)

	csvContent := `nim,name,email,faculty,major,generation,role
9999999001,Ani Fiktif,ani.fiktif.tik26@stu.pnj.ac.id,Teknik Informatika dan Komputer,Teknik Multimedia Digital,2026,voter
9999999002,Budi Fiktif,budi.fiktif.tik26@stu.pnj.ac.id,Teknik Informatika dan Komputer,Teknik Informatika,2026,voter
`

	result, err := svc.BatchImportCSV(strings.NewReader(csvContent))
	require.NoError(t, err)
	assert.Equal(t, 2, result.TotalProcessed)
	assert.Equal(t, 2, result.Imported)
	assert.Equal(t, 0, result.Skipped)
	assert.Empty(t, result.Errors)

	// Pencarian DPT berbasis NIM harus menemukan tepat satu pemili.
	voters, total, err := svc.ListVoters(1, 1, "9999999001", "")
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, voters, 1)
	assert.Equal(t, "Ani Fiktif", voters[0].FullName)
	assert.Equal(t, "ani.fiktif.tik26@stu.pnj.ac.id", voters[0].Email)
	assert.Equal(t, 2026, voters[0].Generation)
	assert.Equal(t, "Teknik Multimedia Digital", voters[0].Major)
	assert.False(t, voters[0].HasVoted)
	assert.Equal(t, "pending", voters[0].NotifyStatus)
}

func TestVoterService_DeleteVoter_Guard(t *testing.T) {
	db, repo := setupTestDB(t)
	cfg := &config.Config{CampusEmailDomain: "kampus.ac.id"}
	svc := NewVoterService(cfg, repo, nil)

	voter, err := svc.CreateVoter(CreateVoterRequest{
		NIM:        "2107411099",
		Name:       "Raka Voting",
		Email:      "raka@kampus.ac.id",
		Faculty:    "FTIK",
		Major:      "Informatika",
		Generation: 2021,
	})
	require.NoError(t, err)

	// Set voter HasVoted = true
	db.Model(&domain.Voter{}).Where("id = ?", voter.ID).Update("has_voted", true)

	// Delete harus dicegah
	err = svc.DeleteVoter(voter.ID)
	assert.ErrorIs(t, err, ErrVoterAlreadyVoted)
}

func TestVoterService_RejectsPrivilegedRole(t *testing.T) {
	_, repo := setupTestDB(t)
	cfg := &config.Config{CampusEmailDomain: "stu.pnj.ac.id"}
	svc := NewVoterService(cfg, repo, nil)

	_, err := svc.CreateVoter(CreateVoterRequest{
		NIM:   "2407411001",
		Name:  "Escalate Attempt",
		Email: "escalate@stu.pnj.ac.id",
		Role:  "admin",
	})
	assert.ErrorIs(t, err, ErrInvalidVoterRole)

	created, err := svc.CreateVoter(CreateVoterRequest{
		NIM:   "2407411002",
		Name:  "Normal Voter",
		Email: "normal@stu.pnj.ac.id",
	})
	require.NoError(t, err)
	assert.Equal(t, "voter", created.Role)

	_, err = svc.UpdateVoter(created.ID, UpdateVoterRequest{Role: "kpu"})
	assert.ErrorIs(t, err, ErrInvalidVoterRole)

	res, err := svc.BatchImportJSON([]CreateVoterRequest{
		{NIM: "2407411003", Name: "Bad Batch", Email: "bad.batch@stu.pnj.ac.id", Role: "admin"},
		{NIM: "2407411004", Name: "Good Batch", Email: "good.batch@stu.pnj.ac.id", Role: "voter"},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Imported)
	assert.Equal(t, 1, res.Skipped)
}

package service

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"pemira-backend/internal/config"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"

	"github.com/google/uuid"
)

var (
	ErrVoterAlreadyVoted  = errors.New("tidak dapat mengubah atau menghapus data pemilih yang sudah memberikan suara")
	ErrDuplicateNIM       = errors.New("NIM sudah terdaftar dalam DPT")
	ErrDuplicateEmail     = errors.New("email sudah terdaftar dalam DPT")
	ErrVoterNotFound      = errors.New("data pemilih tidak ditemukan")
	ErrInvalidVoterData   = errors.New("data pemilih tidak lengkap atau tidak valid")
	ErrInvalidCampusEmail = errors.New("email harus berakhiran dengan domain kampus")
	ErrInvalidVoterRole   = errors.New("role pemilih hanya boleh bernilai 'voter'")
)

type CreateVoterRequest struct {
	NIM        string `json:"nim" binding:"required"`
	Name       string `json:"name" binding:"required"`
	Email      string `json:"email"`
	Faculty    string `json:"faculty"`
	Major      string `json:"major"`
	Generation int    `json:"generation"`
	Role       string `json:"role"`
}

type UpdateVoterRequest struct {
	Name       string `json:"name"`
	Email      string `json:"email"`
	Faculty    string `json:"faculty"`
	Major      string `json:"major"`
	Generation int    `json:"generation"`
	Role       string `json:"role"`
}

type DptStatsResponse struct {
	TotalVoters    int64   `json:"totalVoters"`
	VotedCount     int64   `json:"votedCount"`
	NotVotedCount  int64   `json:"notVotedCount"`
	TurnoutPercent float64 `json:"turnoutPercent"`
	EmailSent      int64   `json:"emailSent"`
	EmailPending   int64   `json:"emailPending"`
	EmailQueued    int64   `json:"emailQueued"`
	EmailFailed    int64   `json:"emailFailed"`
}

type BatchImportResult struct {
	TotalProcessed int      `json:"totalProcessed"`
	Imported       int      `json:"imported"`
	Skipped        int      `json:"skipped"`
	Errors         []string `json:"errors,omitempty"`
}

type VoterService interface {
	CreateVoter(req CreateVoterRequest) (*domain.Voter, error)
	BatchImportCSV(reader io.Reader) (*BatchImportResult, error)
	BatchImportJSON(records []CreateVoterRequest) (*BatchImportResult, error)
	ListVoters(page, limit int, search, status string) ([]domain.Voter, int64, error)
	GetStats() (*DptStatsResponse, error)
	GetVoterByID(id string) (*domain.Voter, error)
	UpdateVoter(id string, req UpdateVoterRequest) (*domain.Voter, error)
	DeleteVoter(id string) error
	ResendNotification(id string) error
	ResendAllPending() error
}

type EmailNotifier interface {
	Enqueue(voterID string)
	TriggerBatch()
}

type voterService struct {
	cfg         *config.Config
	voterRepo   repository.VoterRepository
	emailWorker EmailNotifier
}

func NewVoterService(cfg *config.Config, voterRepo repository.VoterRepository, emailWorker EmailNotifier) VoterService {
	return &voterService{
		cfg:         cfg,
		voterRepo:   voterRepo,
		emailWorker: emailWorker,
	}
}

// campusDomain mengembalikan domain email kampus yang sah. Default-nya
// mengikuti domain resmi PNJ bila konfigurasi tidak diisi.
func (s *voterService) campusDomain() string {
	if s.cfg != nil && s.cfg.CampusEmailDomain != "" {
		return strings.ToLower(strings.TrimSpace(s.cfg.CampusEmailDomain))
	}
	return defaultCampusDomain
}

// defaultCampusDomain adalah domain email kampus bawaan.
const defaultCampusDomain = "stu.pnj.ac.id"

// validateCampusEmail memastikan email pemilih berada pada domain kampus.
//
// Aturan ini wajib berlaku karena identitas pemungutan suara pada DPT
// dicocokkan dengan akun Google SSO Campus. Bila email dari domain lain
// diterima, akun SSO yang slamming dan identitas-itik bisa terpisah, dan
// email notifikasi bisa terkirim ke pihak di luar kampus.
//
// Email kosong TIDAK dianggap error di sini; pemanggil yang mengosongkan
// email akan mengisinya dari domain kampus terlebih dahulu.
func (s *voterService) validateCampusEmail(email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil
	}
	domain := s.campusDomain()
	if domain == "" {
		return nil
	}
	if !strings.HasSuffix(email, "@"+domain) {
		return fmt.Errorf("%w: %s (harus berakhiran @%s)", ErrInvalidCampusEmail, maskEmailLocal(email), domain)
	}
	return nil
}

// maskEmailLocal menyamarkan bagian lokal email agar pesan error tidak
// membocorkan data pribadi ke dalam log atau respons API.
func maskEmailLocal(email string) string {
	if idx := strings.Index(email, "@"); idx > 0 {
		local := email[:idx]
		if len(local) <= 2 {
			return strings.Repeat("*", len(local)) + email[idx:]
		}
		return local[:2] + strings.Repeat("*", len(local)-2) + email[idx:]
	}
	return "***"
}

// normalizeVoterRole memastikan entitas Voter hanya dapat memiliki role 'voter'.
// Akun panitia/admin tidak pernah dikelola melalui DPT, melainkan melalui admin_users.
func normalizeVoterRole(raw string) (string, error) {
	role := strings.ToLower(strings.TrimSpace(raw))
	if role == "" || role == "voter" {
		return "voter", nil
	}
	return "", ErrInvalidVoterRole
}

func (s *voterService) CreateVoter(req CreateVoterRequest) (*domain.Voter, error) {
	nim := strings.TrimSpace(req.NIM)
	name := strings.TrimSpace(req.Name)
	email := strings.ToLower(strings.TrimSpace(req.Email))
	faculty := strings.TrimSpace(req.Faculty)
	major := strings.TrimSpace(req.Major)

	if nim == "" || name == "" {
		return nil, ErrInvalidVoterData
	}

	gen := req.Generation
	if gen <= 0 {
		if len(nim) >= 2 {
			if pNum, err := strconv.Atoi(nim[:2]); err == nil {
				gen = 2000 + pNum
			}
		}
		if gen <= 0 {
			gen = time.Now().Year()
		}
	}

	deptCode := ResolveDepartmentCode(faculty, major)
	if faculty == "" {
		faculty = DepartmentMapping[deptCode]
	}
	if major == "" {
		major = faculty
	}

	if email == "" {
		campusDomain := "stu.pnj.ac.id"
		if s.cfg != nil && s.cfg.CampusEmailDomain != "" {
			campusDomain = s.cfg.CampusEmailDomain
		}
		email = GenerateVoterEmail(name, nim, campusDomain, deptCode)
	}

	// Email wajib berada pada domain kampus.
	if err := s.validateCampusEmail(email); err != nil {
		return nil, err
	}

	// Periksa apakah NIM sudah terdaftar
	existingNIM, _ := s.voterRepo.FindByNIM(nim)
	if existingNIM != nil {
		return nil, ErrDuplicateNIM
	}

	// Periksa apakah Email sudah terdaftar
	existingEmail, _ := s.voterRepo.FindByEmail(email)
	if existingEmail != nil {
		return nil, ErrDuplicateEmail
	}

	role, err := normalizeVoterRole(req.Role)
	if err != nil {
		return nil, err
	}

	voter := &domain.Voter{
		ID:           uuid.New().String(),
		NIM:          nim,
		FullName:     name,
		Email:        email,
		Faculty:      faculty,
		Major:        major,
		Generation:   gen,
		Role:         role,
		HasVoted:     false,
		NotifyStatus: "pending",
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}

	if err := s.voterRepo.Create(voter); err != nil {
		return nil, fmt.Errorf("gagal menyimpan voter: %w", err)
	}

	// Enqueue email notifikasi
	if s.emailWorker != nil {
		s.emailWorker.Enqueue(voter.ID)
	}

	return voter, nil
}

// ParseDPTCSV mengubah isi berkas CSV DPT menjadi daftar CreateVoterRequest
// memakai pemetaan kolom yang sama persis dengan importer produksi.
//
// Fungsi ini diekstrak dari BatchImportCSV agar berkas DPT dapat divalidasi
// (cek duplikat/kolom kosong) oleh CLI `cmd/dpt-verify` tanpa harus terhubung
// ke database. Karena logikanya sama, hasil validasi selalu cocok dengan
// apa yang akan terjadi saat import.
//
// Catatan: input di-buffer seluruhnya ke memori (DPT berukuran ribuan baris,
// tidak besar) sehingga pemarsing tidak bergantung pada reader yang dapat
// di-seek. Ini menutup bug lama di mana baris header ikut terlewat bila
// reader bukan io.Seeker.
func ParseDPTCSV(reader io.Reader) ([]CreateVoterRequest, error) {
	content, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("gagal membaca CSV: %w", err)
	}
	if len(content) == 0 {
		return nil, nil
	}

	csvReader := csv.NewReader(bytes.NewReader(content))
	csvReader.TrimLeadingSpace = true

	// Deteksi pemisah koma vs titik koma dari baris pertama.
	firstLine, err := csvReader.Read()
	if err != nil {
		return nil, fmt.Errorf("format CSV tidak valid atau kosong: %w", err)
	}

	delimiter := rune(',')
	if len(firstLine) == 1 && strings.Contains(firstLine[0], ";") {
		delimiter = ';'
	}

	csvReader = csv.NewReader(bytes.NewReader(content))
	csvReader.Comma = delimiter
	csvReader.TrimLeadingSpace = true

	records, err := csvReader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("gagal membaca CSV: %w", err)
	}

	if len(records) == 0 {
		return nil, nil
	}

	// Parsing header baris 0
	header := records[0]
	colMap := make(map[string]int)
	for idx, col := range header {
		cleanCol := strings.ToLower(strings.TrimSpace(col))
		cleanCol = strings.ReplaceAll(cleanCol, "_", "")
		cleanCol = strings.ReplaceAll(cleanCol, " ", "")
		colMap[cleanCol] = idx
	}

	var voterRequests []CreateVoterRequest
	for rowIdx := 1; rowIdx < len(records); rowIdx++ {
		row := records[rowIdx]
		if len(row) == 0 || (len(row) == 1 && strings.TrimSpace(row[0]) == "") {
			continue
		}

		getVal := func(keys ...string) string {
			for _, k := range keys {
				if idx, found := colMap[k]; found && idx < len(row) {
					return strings.TrimSpace(row[idx])
				}
			}
			return ""
		}

		nim := getVal("nim", "nomorindukmahasiswa")
		name := getVal("name", "fullname", "nama", "namalengkap")
		email := getVal("email", "emailkampus", "mail")
		faculty := getVal("faculty", "fakultas")
		major := getVal("major", "jurusan", "prodi")
		genStr := getVal("generation", "angkatan", "tahun")
		role := getVal("role", "peran")

		gen, _ := strconv.Atoi(genStr)
		if gen <= 0 {
			gen = time.Now().Year()
		}

		voterRequests = append(voterRequests, CreateVoterRequest{
			NIM:        nim,
			Name:       name,
			Email:      email,
			Faculty:    faculty,
			Major:      major,
			Generation: gen,
			Role:       role,
		})
	}

	return voterRequests, nil
}

func (s *voterService) BatchImportCSV(reader io.Reader) (*BatchImportResult, error) {
	voterRequests, err := ParseDPTCSV(reader)
	if err != nil {
		return nil, err
	}
	if len(voterRequests) == 0 {
		return &BatchImportResult{}, nil
	}
	return s.BatchImportJSON(voterRequests)
}

// DepartmentMapping memetakan 7 kode jurusan resmi PNJ ke nama jurusan lengkapnya
var DepartmentMapping = map[string]string{
	"tik": "Teknik Informatika dan Komputer",
	"tm":  "Teknik Mesin",
	"ts":  "Teknik Sipil",
	"te":  "Teknik Elektro",
	"ak":  "Akuntansi",
	"an":  "Administrasi Niaga",
	"tgp": "Teknik Grafika dan Penerbitan",
}

// ResolveDepartmentCode mendeteksi kode singkatan jurusan resmi (tik, tm, ts, te, ak, an, tgp)
// dari teks fakultas, jurusan, prodi, atau kode kelas.
func ResolveDepartmentCode(faculty, major string) string {
	combined := strings.ToLower(strings.TrimSpace(faculty + " " + major))
	if combined == "" {
		return "tik"
	}

	tokens := strings.FieldsFunc(combined, func(r rune) bool {
		return r == ' ' || r == '-' || r == '_' || r == '/' || r == '.' || r == ',' || r == '(' || r == ')'
	})
	for _, t := range tokens {
		switch t {
		case "tm":
			return "tm"
		case "ts":
			return "ts"
		case "te":
			return "te"
		case "ak":
			return "ak"
		case "an":
			return "an"
		case "tgp":
			return "tgp"
		case "tik":
			return "tik"
		}
	}

	switch {
	case strings.Contains(combined, "mesin") || strings.Contains(combined, "manufaktur") || strings.Contains(combined, "pembangkit"):
		return "tm"
	case strings.Contains(combined, "sipil") || strings.Contains(combined, "konstruksi") || strings.Contains(combined, "jalan dan jembatan"):
		return "ts"
	case strings.Contains(combined, "elektro") || strings.Contains(combined, "listrik") || strings.Contains(combined, "telekomunikasi") || strings.Contains(combined, "elektronika") || strings.Contains(combined, "otomasi"):
		return "te"
	case strings.Contains(combined, "akuntansi") || strings.Contains(combined, "akutansi") || strings.Contains(combined, "perbankan") || strings.Contains(combined, "keuangan"):
		return "ak"
	case strings.Contains(combined, "administrasi niaga") || strings.Contains(combined, "niaga") || strings.Contains(combined, "bisnis") || strings.Contains(combined, "pemasaran") || strings.Contains(combined, "mice"):
		return "an"
	case strings.Contains(combined, "grafika") || strings.Contains(combined, "penerbitan") || strings.Contains(combined, "desain grafis") || strings.Contains(combined, "jurnalistik") || strings.Contains(combined, "cetak"):
		return "tgp"
	case strings.Contains(combined, "informatika") || strings.Contains(combined, "komputer") || strings.Contains(combined, "multimedia") || strings.Contains(combined, "siber") || strings.Contains(combined, "rks") || strings.Contains(combined, "tmd") || strings.Contains(combined, "tmj"):
		return "tik"
	default:
		return "tik"
	}
}

// GenerateVoterEmail menghasilkan format email kampus resmi Opsi B: nama.lengkap.<dept><angkatan>@stu.pnj.ac.id
// Default dept adalah "tik", dapat disesuaikan untuk 7 jurusan kampus (tm, ts, te, ak, an, tgp, tik).
func GenerateVoterEmail(name, nim, domainName string, dept ...string) string {
	if domainName == "" {
		domainName = "stu.pnj.ac.id"
	}
	deptCode := "tik"
	if len(dept) > 0 && strings.TrimSpace(dept[0]) != "" {
		deptCode = strings.ToLower(strings.TrimSpace(dept[0]))
	}
	clean := strings.ToLower(strings.TrimSpace(name))
	var sb strings.Builder
	lastDot := false
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
			lastDot = false
		} else if !lastDot {
			sb.WriteRune('.')
			lastDot = true
		}
	}
	dotName := strings.Trim(sb.String(), ".")
	prefix := "24"
	cleanNIM := strings.TrimSpace(nim)
	if len(cleanNIM) >= 2 {
		prefix = cleanNIM[:2]
	}
	return fmt.Sprintf("%s.%s%s@%s", dotName, deptCode, prefix, domainName)
}

func (s *voterService) BatchImportJSON(records []CreateVoterRequest) (*BatchImportResult, error) {
	result := &BatchImportResult{
		TotalProcessed: len(records),
		Errors:         make([]string, 0),
	}

	if len(records) == 0 {
		return result, nil
	}

	var toInsert []domain.Voter
	seenNIM := make(map[string]bool)
	seenEmail := make(map[string]bool)

	for i, req := range records {
		nim := strings.TrimSpace(req.NIM)
		name := strings.TrimSpace(req.Name)
		email := strings.ToLower(strings.TrimSpace(req.Email))

		if nim == "" || name == "" {
			result.Skipped++
			result.Errors = append(result.Errors, fmt.Sprintf("Baris %d: NIM atau Nama kosong", i+1))
			continue
		}

		faculty := strings.TrimSpace(req.Faculty)
		major := strings.TrimSpace(req.Major)
		deptCode := ResolveDepartmentCode(faculty, major)

		if faculty == "" {
			faculty = DepartmentMapping[deptCode]
		}
		if major == "" {
			major = faculty
		}

		// Jika kolom email kosong di file sumber, auto-generate sesuai format Opsi B dengan kode jurusan
		if email == "" {
			campusDomain := "stu.pnj.ac.id"
			if s.cfg != nil && s.cfg.CampusEmailDomain != "" {
				campusDomain = s.cfg.CampusEmailDomain
			}
			email = GenerateVoterEmail(name, nim, campusDomain, deptCode)
		}

		// Email wajib berada pada domain kampus. Baris yang melanggar
		// dilewati (bukan menggagalkan seluruh import) dan alasannya
		// dicatat agar admin tahu baris mana yang perlu diperbaiki.
		if err := s.validateCampusEmail(email); err != nil {
			result.Skipped++
			result.Errors = append(result.Errors, fmt.Sprintf("Baris %d: %s", i+1, err.Error()))
			continue
		}

		gen := req.Generation
		if gen <= 0 {
			if len(nim) >= 2 {
				if pNum, err := strconv.Atoi(nim[:2]); err == nil {
					gen = 2000 + pNum
				}
			}
			if gen <= 0 {
				gen = time.Now().Year()
			}
		}

		if seenNIM[nim] || seenEmail[email] {
			result.Skipped++
			continue
		}

		// Cek keberadaan di database
		if existing, _ := s.voterRepo.FindByNIM(nim); existing != nil {
			result.Skipped++
			continue
		}
		if existing, _ := s.voterRepo.FindByEmail(email); existing != nil {
			result.Skipped++
			continue
		}

		seenNIM[nim] = true
		seenEmail[email] = true

		role, err := normalizeVoterRole(req.Role)
		if err != nil {
			result.Skipped++
			result.Errors = append(result.Errors, fmt.Sprintf("Baris %d: %s", i+1, err.Error()))
			continue
		}

		toInsert = append(toInsert, domain.Voter{
			ID:           uuid.New().String(),
			NIM:          nim,
			FullName:     name,
			Email:        email,
			Faculty:      faculty,
			Major:        major,
			Generation:   gen,
			Role:         role,
			HasVoted:     false,
			NotifyStatus: "pending",
			CreatedAt:    time.Now(),
			UpdatedAt:    time.Now(),
		})
	}

	if len(toInsert) > 0 {
		affected, err := s.voterRepo.BatchCreate(toInsert)
		if err != nil {
			return nil, fmt.Errorf("gagal batch create voters: %w", err)
		}
		result.Imported = int(affected)

		// Trigger worker agar memproses pengiriman email
		if s.emailWorker != nil {
			s.emailWorker.TriggerBatch()
		}
	}

	return result, nil
}

func (s *voterService) ListVoters(page, limit int, search, status string) ([]domain.Voter, int64, error) {
	if page < 1 {
		page = 1
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	offset := (page - 1) * limit

	return s.voterRepo.FindAll(offset, limit, search, status)
}

func (s *voterService) GetStats() (*DptStatsResponse, error) {
	total, voted, err := s.voterRepo.GetTurnoutStats()
	if err != nil {
		return nil, err
	}

	_, pending, queued, sent, failed, err := s.voterRepo.GetNotifyStats()
	if err != nil {
		return nil, err
	}

	notVoted := total - voted
	var turnout float64
	if total > 0 {
		turnout = float64(voted) / float64(total) * 100.0
	}

	return &DptStatsResponse{
		TotalVoters:    total,
		VotedCount:     voted,
		NotVotedCount:  notVoted,
		TurnoutPercent: turnout,
		EmailSent:      sent,
		EmailPending:   pending,
		EmailQueued:    queued,
		EmailFailed:    failed,
	}, nil
}

func (s *voterService) GetVoterByID(id string) (*domain.Voter, error) {
	voter, err := s.voterRepo.FindByID(id)
	if err != nil {
		return nil, ErrVoterNotFound
	}
	return voter, nil
}

func (s *voterService) UpdateVoter(id string, req UpdateVoterRequest) (*domain.Voter, error) {
	voter, err := s.voterRepo.FindByID(id)
	if err != nil || voter == nil {
		return nil, ErrVoterNotFound
	}

	if req.Name != "" {
		voter.FullName = strings.TrimSpace(req.Name)
	}
	if req.Email != "" {
		newEmail := strings.ToLower(strings.TrimSpace(req.Email))
		if newEmail != voter.Email {
			if err := s.validateCampusEmail(newEmail); err != nil {
				return nil, err
			}
			if existing, _ := s.voterRepo.FindByEmail(newEmail); existing != nil && existing.ID != voter.ID {
				return nil, ErrDuplicateEmail
			}
			voter.Email = newEmail
		}
	}
	if req.Faculty != "" {
		voter.Faculty = strings.TrimSpace(req.Faculty)
	}
	if req.Major != "" {
		voter.Major = strings.TrimSpace(req.Major)
	}
	if req.Generation > 0 {
		voter.Generation = req.Generation
	}
	if req.Role != "" {
		role, err := normalizeVoterRole(req.Role)
		if err != nil {
			return nil, err
		}
		voter.Role = role
	}
	voter.UpdatedAt = time.Now()

	if err := s.voterRepo.Update(voter); err != nil {
		return nil, fmt.Errorf("gagal update voter: %w", err)
	}

	return voter, nil
}

func (s *voterService) DeleteVoter(id string) error {
	voter, err := s.voterRepo.FindByID(id)
	if err != nil || voter == nil {
		return ErrVoterNotFound
	}

	// Pemilih yang sudah memberikan suara dilarang keras dihapus dari DPT
	if voter.HasVoted {
		return ErrVoterAlreadyVoted
	}

	return s.voterRepo.Delete(id)
}

func (s *voterService) ResendNotification(id string) error {
	voter, err := s.voterRepo.FindByID(id)
	if err != nil || voter == nil {
		return ErrVoterNotFound
	}

	_ = s.voterRepo.UpdateNotifyStatus(voter.ID, "pending", nil)
	if s.emailWorker != nil {
		s.emailWorker.Enqueue(voter.ID)
	}
	return nil
}

func (s *voterService) ResendAllPending() error {
	if s.emailWorker != nil {
		s.emailWorker.TriggerBatch()
	}
	return nil
}

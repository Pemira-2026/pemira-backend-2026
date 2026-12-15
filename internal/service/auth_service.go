package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"pemira-backend/internal/config"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"
	"pemira-backend/pkg/redis"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

type JWTClaims struct {
	VoterID string `json:"voterId"`
	NIM     string `json:"nim"`
	Email   string `json:"email"`
	Role    string `json:"role"`
	Major   string `json:"major"`
	jwt.RegisteredClaims
}

type AuthService interface {
	GenerateOAuthState(ctx context.Context) (string, error)
	ValidateOAuthState(ctx context.Context, state string) (bool, error)
	GenerateJWT(voter *domain.Voter) (string, error)
	ValidateJWT(tokenStr string) (*JWTClaims, error)
	GetVoterByEmail(email string) (*domain.Voter, error)
	CreateMockVoterIfNotExist(email, nim, name, major string) (*domain.Voter, error)
	RegisterVoterIfNotExist(email, name string) (*domain.Voter, error)
}

type authService struct {
	voterRepo    repository.VoterRepository
	redisService *redis.RedisService
	cfg          *config.Config

	// usedStates provides single-use protection for the stateless HMAC OAuth
	// state fallback when Redis is unavailable. Redis-backed states are deleted
	// atomically after validation.
	usedStates sync.Map // state string -> expiry unix (int64)
}

func NewAuthService(
	voterRepo repository.VoterRepository,
	redisService *redis.RedisService,
	cfg *config.Config,
) AuthService {
	return &authService{
		voterRepo:    voterRepo,
		redisService: redisService,
		cfg:          cfg,
	}
}

// GenerateOAuthState membuat token state acak berumur 5 menit di Redis untuk mencegah OAuth Login CSRF
// Jika Redis tidak tersedia, menggunakan fallback stateless HMAC-signed state
func (s *authService) GenerateOAuthState(ctx context.Context) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	nonce := hex.EncodeToString(b)

	// Jika Redis aktif, simpan state acak di Redis dengan TTL 5 menit
	if s.redisService != nil && s.redisService.IsAvailable() {
		err := s.redisService.SetWithTTL(ctx, "oauth:state:"+nonce, "valid", 5*time.Minute)
		if err == nil {
			return nonce, nil
		}
	}

	// Fallback saat Redis offline: Stateless HMAC-signed OAuth state
	exp := time.Now().Add(5 * time.Minute).Unix()
	payload := fmt.Sprintf("%d:%s", exp, nonce)
	mac := hmac.New(sha256.New, []byte(s.cfg.JWTSecret))
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))

	return fmt.Sprintf("st.%s.%s", payload, sig), nil
}

// ValidateOAuthState memvalidasi state OAuth baik via Redis maupun stateless HMAC fallback
func (s *authService) ValidateOAuthState(ctx context.Context, state string) (bool, error) {
	// 1. Cek apakah state merupakan fallback stateless HMAC
	if strings.HasPrefix(state, "st.") {
		parts := strings.Split(state, ".")
		if len(parts) != 3 {
			return false, errors.New("invalid stateless oauth state format")
		}

		payload := parts[1]
		sigHex := parts[2]

		expectedSig, err := hex.DecodeString(sigHex)
		if err != nil {
			return false, errors.New("invalid signature encoding in oauth state")
		}

		mac := hmac.New(sha256.New, []byte(s.cfg.JWTSecret))
		mac.Write([]byte(payload))
		if !hmac.Equal(mac.Sum(nil), expectedSig) {
			return false, errors.New("invalid or tampered oauth state signature")
		}

		payloadParts := strings.Split(payload, ":")
		if len(payloadParts) != 2 {
			return false, errors.New("invalid oauth state payload")
		}

		expUnix, err := strconv.ParseInt(payloadParts[0], 10, 64)
		if err != nil || time.Now().Unix() > expUnix {
			return false, errors.New("oauth state has expired")
		}

		// Single-use protection for the Redis-less fallback. Without this,
		// a captured state could be replayed on another login attempt.
		if _, loaded := s.usedStates.LoadOrStore(state, expUnix); loaded {
			return false, errors.New("oauth state has already been used")
		}
		s.cleanupUsedStates()

		return true, nil
	}

	// 2. Validasi via Redis session store
	if s.redisService == nil || !s.redisService.IsAvailable() {
		return false, errors.New("redis session store unavailable to validate state")
	}

	val, err := s.redisService.Get(ctx, "oauth:state:"+state)
	if err != nil || val == "" {
		return false, errors.New("invalid or expired oauth state")
	}
	_ = s.redisService.ReleaseLock(ctx, "oauth:state:"+state)
	return true, nil
}

func (s *authService) GenerateJWT(voter *domain.Voter) (string, error) {
	claims := JWTClaims{
		VoterID: voter.ID,
		NIM:     voter.NIM,
		Email:   voter.Email,
		Role:    voter.Role,
		Major:   voter.Major,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(12 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			Issuer:    "pemira-2026-auth",
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(s.cfg.JWTSecret))
}

func (s *authService) ValidateJWT(tokenStr string) (*JWTClaims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &JWTClaims{}, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(s.cfg.JWTSecret), nil
	})

	if err != nil {
		return nil, err
	}

	claims, ok := token.Claims.(*JWTClaims)
	if !ok || !token.Valid {
		return nil, errors.New("invalid jwt token")
	}

	return claims, nil
}

func (s *authService) GetVoterByEmail(email string) (*domain.Voter, error) {
	return s.voterRepo.FindByEmail(email)
}

func (s *authService) cleanupUsedStates() {
	now := time.Now().Unix()
	s.usedStates.Range(func(key, value interface{}) bool {
		if exp, ok := value.(int64); ok && exp < now {
			s.usedStates.Delete(key)
		}
		return true
	})
}

func (s *authService) CreateMockVoterIfNotExist(email, nim, name, major string) (*domain.Voter, error) {
	voter, err := s.voterRepo.FindByEmail(email)
	if err == nil && voter != nil {
		return voter, nil
	}

	newVoter := domain.Voter{
		ID:         "voter-" + hex.EncodeToString([]byte(nim)),
		NIM:        nim,
		FullName:   name,
		Email:      email,
		Faculty:    "Teknik",
		Major:      major,
		Generation: 2023,
		Role:       "voter",
		HasVoted:   false,
	}

	if err := s.voterRepo.Create(&newVoter); err != nil {
		return nil, err
	}
	return &newVoter, nil
}

// RegisterVoterIfNotExist mendaftarkan email kampus terverifikasi ke DPT saat
// login pertama. Mode deploy: total DPT & partisipasi real-time mengikuti
// login nyata @stu.pnj.ac.id. Aman terhadap duplikat: jika email/NIM sudah
// ada (termasuk race dua login paralel), baris existing dikembalikan.
// Tidak mengirim email notifikasi agar login massal hari-H tidak memicu
// banjir SMTP.
func (s *authService) RegisterVoterIfNotExist(email, name string) (*domain.Voter, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return nil, errors.New("email kampus wajib diisi")
	}

	if existing, err := s.voterRepo.FindByEmail(normalized); err == nil && existing != nil {
		return existing, nil
	}

	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		trimmedName = normalized
	}

	faculty := "Teknik"
	major := "Teknik Informatika dan Komputer"
	if s.cfg != nil {
		if s.cfg.VoterAutoRegisterFaculty != "" {
			faculty = s.cfg.VoterAutoRegisterFaculty
		}
		if s.cfg.VoterAutoRegisterMajor != "" {
			major = s.cfg.VoterAutoRegisterMajor
		}
	}

	for attempt := 1; attempt <= 5; attempt++ {
		nim := deriveNIMFromEmail(normalized, attempt)

		// NIM sudah dipakai email lain → coba varian sufiks.
		if existing, _ := s.voterRepo.FindByNIM(nim); existing != nil {
			continue
		}

		voter := &domain.Voter{
			ID:           uuid.New().String(),
			NIM:          nim,
			FullName:     trimmedName,
			Email:        normalized,
			Faculty:      faculty,
			Major:        major,
			Generation:   deriveGenerationFromNIM(nim),
			Role:         "voter",
			HasVoted:     false,
			NotifyStatus: "pending",
			CreatedAt:    time.Now(),
			UpdatedAt:    time.Now(),
		}

		if err := s.voterRepo.Create(voter); err == nil {
			return voter, nil
		}

		// Race: email sudah dibuat oleh login paralel → pakai baris tersebut.
		if existing, err := s.voterRepo.FindByEmail(normalized); err == nil && existing != nil {
			return existing, nil
		}
	}

	return nil, fmt.Errorf("gagal mendaftarkan pemilih %s ke DPT", normalized)
}

// deriveNIMFromEmail menurunkan NIM dari bagian lokal email kampus:
// 13523001@stu.pnj.ac.id → "13523001"; format nama → slug alfanumerik.
// attempt > 1 menambahkan sufiks angka untuk menghindari bentrok NIM.
func deriveNIMFromEmail(email string, attempt int) string {
	local := strings.ToLower(strings.TrimSpace(strings.SplitN(email, "@", 2)[0]))

	var b strings.Builder
	lastDash := false
	for _, r := range local {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}

	nim := strings.Trim(b.String(), "-")
	if nim == "" {
		nim = "stu"
	}
	if len(nim) > 20 {
		nim = nim[:20]
	}
	if attempt > 1 {
		nim = fmt.Sprintf("%s-%d", nim, attempt)
	}
	return nim
}

// deriveGenerationFromNIM memperlakukan 2 digit awal NIM sebagai angkatan
// (13523001 → 2013). Jika tidak masuk akal, pakai tahun berjalan.
func deriveGenerationFromNIM(nim string) int {
	if len(nim) >= 2 {
		if p, err := strconv.Atoi(nim[:2]); err == nil {
			gen := 2000 + p
			if gen >= 2010 && gen <= time.Now().Year()+1 {
				return gen
			}
		}
	}
	return time.Now().Year()
}

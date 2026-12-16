package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"pemira-backend/internal/config"
	"pemira-backend/internal/database"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"
	"pemira-backend/internal/service"
	"pemira-backend/pkg/redis"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupAuthCallbackTest(t *testing.T, tokenURL, userInfoURL string) (*AuthHandler, service.AuthService, func()) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		ServerEnv:          "test",
		DBDriver:           "sqlite",
		DBName:             ":memory:",
		DBMaxOpenConns:     1,
		DBMaxIdleConns:     1,
		DBConnMaxLifetime:  1 * time.Minute,
		JWTSecret:          "test-jwt-secret-long-enough-32-chars!!",
		GoogleClientID:     "test-client-id",
		GoogleClientSecret: "test-client-secret",
		GoogleRedirectURL:  "https://api-pemira.pnj.ac.id/api/v1/auth/google/callback",
		CampusEmailDomain:  "stu.pnj.ac.id",
		VoterFrontendURL:   "https://pemira.pnj.ac.id",
	}

	db, err := database.Connect(cfg)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(db))

	sqlDB, err := db.DB()
	require.NoError(t, err)

	voterRepo := repository.NewVoterRepository(db)
	chairRepo := repository.NewChairRepository(db)
	require.NoError(t, voterRepo.Create(&domain.Voter{
		ID:         "voter-oauth-1",
		NIM:        "2307411001",
		FullName:   "Mahasiswa PNJ",
		Email:      "mahasiswa@stu.pnj.ac.id",
		Faculty:    "Teknik Informatika dan Komputer",
		Major:      "Teknik Informatika",
		Generation: 2023,
		Role:       "voter",
	}))

	authSvc := service.NewAuthService(voterRepo, &redis.RedisService{Client: nil}, cfg)
	h := NewAuthHandler(authSvc, voterRepo, chairRepo, cfg)
	h.oauthConfig.Endpoint.TokenURL = tokenURL
	h.userInfoURL = userInfoURL

	cleanup := func() {
		_ = sqlDB.Close()
	}
	return h, authSvc, cleanup
}

func TestGoogleCallbackUsesBearerHeaderAndNoQueryToken(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "secret-oauth-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer tokenSrv.Close()

	var capturedAuthHeader string
	var capturedQueryToken string
	userInfoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAuthHeader = r.Header.Get("Authorization")
		capturedQueryToken = r.URL.Query().Get("access_token")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"email":          "mahasiswa@stu.pnj.ac.id",
			"name":           "Mahasiswa PNJ",
			"verified_email": true,
		})
	}))
	defer userInfoSrv.Close()

	h, authSvc, cleanup := setupAuthCallbackTest(t, tokenSrv.URL, userInfoSrv.URL)
	defer cleanup()

	state, err := authSvc.GenerateOAuthState(context.Background())
	require.NoError(t, err)

	r := gin.New()
	r.GET("/api/v1/auth/google/callback", h.GoogleCallback)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/google/callback?state="+state+"&code=test-auth-code", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusTemporaryRedirect, w.Code)
	assert.Equal(t, "Bearer secret-oauth-access-token", capturedAuthHeader)
	assert.Empty(t, capturedQueryToken, "access_token must not be placed in query string")
	assert.True(t, strings.HasPrefix(w.Header().Get("Location"), "https://pemira.pnj.ac.id/auth/callback#token="))
}

func TestGoogleCallbackRejectsUpstreamUserInfoErrorWithoutLeak(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "secret-oauth-access-token",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer tokenSrv.Close()

	userInfoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"internal upstream token detail xyz"}}`))
	}))
	defer userInfoSrv.Close()

	h, authSvc, cleanup := setupAuthCallbackTest(t, tokenSrv.URL, userInfoSrv.URL)
	defer cleanup()

	state, err := authSvc.GenerateOAuthState(context.Background())
	require.NoError(t, err)

	r := gin.New()
	r.GET("/api/v1/auth/google/callback", h.GoogleCallback)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/google/callback?state="+state+"&code=test-auth-code", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadGateway, w.Code)
	assert.NotContains(t, w.Body.String(), "internal upstream token detail xyz")
}

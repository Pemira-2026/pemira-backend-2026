package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"pemira-backend/internal/config"
	"pemira-backend/internal/database"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/middleware"
	"pemira-backend/internal/repository"
	"pemira-backend/internal/service"
	"pemira-backend/pkg/redis"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

type adminAuthTestEnv struct {
	router      *gin.Engine
	db          *gorm.DB
	authService service.AuthService
}

func setupAdminAuthTest(t *testing.T) *adminAuthTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		ServerEnv:         "test",
		DBDriver:          "sqlite",
		DBName:            ":memory:",
		DBMaxOpenConns:    1,
		DBMaxIdleConns:    1,
		DBConnMaxLifetime: 1 * time.Minute,
		JWTSecret:         "test-jwt-secret-long-enough-32-chars!!",
	}

	db, err := database.Connect(cfg)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(db))

	adminRepo := repository.NewAdminRepository(db)
	auditRepo := repository.NewAuditRepository(db)
	voterRepo := repository.NewVoterRepository(db)
	ballotRepo := repository.NewBallotRepository(db)

	authService := service.NewAuthService(voterRepo, &redis.RedisService{Client: nil}, cfg)
	adminAuthHandler := NewAdminAuthHandler(adminRepo, auditRepo, authService)
	adminHandler := NewAdminHandler(voterRepo, ballotRepo, auditRepo, &redis.RedisService{Client: nil}, cfg, nil)

	hash, err := bcrypt.GenerateFromPassword([]byte("KpuPanitia2026!"), bcrypt.MinCost)
	require.NoError(t, err)

	require.NoError(t, adminRepo.Create(&domain.AdminUser{
		ID:           "admin-kpu-test",
		Username:     "ketua_kpu",
		Email:        "kpu@pnj.ac.id",
		PasswordHash: string(hash),
		FullName:     "Ketua KPU Uji",
		Role:         "kpu",
		IsActive:     true,
	}))

	inactiveHash, err := bcrypt.GenerateFromPassword([]byte("InactivePass123!"), bcrypt.MinCost)
	require.NoError(t, err)
	inactiveUser := &domain.AdminUser{
		ID:           "admin-nonaktif",
		Username:     "nonaktif",
		Email:        "nonaktif@pnj.ac.id",
		PasswordHash: string(inactiveHash),
		FullName:     "Panitia Nonaktif",
		Role:         "bawaslu",
		IsActive:     true,
	}
	require.NoError(t, adminRepo.Create(inactiveUser))
	require.NoError(t, db.Model(&domain.AdminUser{}).Where("id = ?", inactiveUser.ID).Update("is_active", false).Error)

	r := gin.New()
	adminGroup := r.Group("/api/v1/admin")
	adminGroup.POST("/auth/login", adminAuthHandler.Login)
	adminGroup.GET("/auth/me", middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu", "saksi"), adminAuthHandler.Me)
	adminGroup.GET("/turnout", middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu", "saksi"), adminHandler.GetTurnout)

	return &adminAuthTestEnv{
		router:      r,
		db:          db,
		authService: authService,
	}
}

func TestAdminLoginAndMeSuccess(t *testing.T) {
	env := setupAdminAuthTest(t)

	body := []byte(`{"username":"ketua_kpu","password":"KpuPanitia2026!"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Token string `json:"token"`
		Admin struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Name     string `json:"name"`
			Email    string `json:"email"`
			Role     string `json:"role"`
		} `json:"admin"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.Token)
	assert.Equal(t, "ketua_kpu", resp.Admin.Username)
	assert.Equal(t, "kpu", resp.Admin.Role)

	// Token harus valid untuk /admin/auth/me
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/auth/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+resp.Token)
	meW := httptest.NewRecorder()
	env.router.ServeHTTP(meW, meReq)
	require.Equal(t, http.StatusOK, meW.Code)

	// Token juga harus valid untuk endpoint admin lainnya (/admin/turnout)
	turnoutReq := httptest.NewRequest(http.MethodGet, "/api/v1/admin/turnout", nil)
	turnoutReq.Header.Set("Authorization", "Bearer "+resp.Token)
	turnoutW := httptest.NewRecorder()
	env.router.ServeHTTP(turnoutW, turnoutReq)
	require.Equal(t, http.StatusOK, turnoutW.Code)
}

func TestAdminLoginRejectsWrongPasswordAndInactiveUser(t *testing.T) {
	env := setupAdminAuthTest(t)

	// Password salah -> 401
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/auth/login", bytes.NewReader([]byte(`{"username":"kpu@pnj.ac.id","password":"salah-password"}`)))
	badReq.Header.Set("Content-Type", "application/json")
	badW := httptest.NewRecorder()
	env.router.ServeHTTP(badW, badReq)
	assert.Equal(t, http.StatusUnauthorized, badW.Code)

	// Akun nonaktif -> 403
	inactiveReq := httptest.NewRequest(http.MethodPost, "/api/v1/admin/auth/login", bytes.NewReader([]byte(`{"username":"nonaktif","password":"InactivePass123!"}`)))
	inactiveReq.Header.Set("Content-Type", "application/json")
	inactiveW := httptest.NewRecorder()
	env.router.ServeHTTP(inactiveW, inactiveReq)
	assert.Equal(t, http.StatusForbidden, inactiveW.Code)

	// Audit log harus mencatat kegagalan
	var count int64
	require.NoError(t, env.db.Model(&domain.AuditLog{}).Where("action = ?", "ADMIN_LOGIN_FAILED").Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestAdminMeRejectsUnauthorizedAndVoterRole(t *testing.T) {
	env := setupAdminAuthTest(t)

	// Tanpa token -> 401
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/auth/me", nil))
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// Token role voter -> 403
	voterToken, err := env.authService.GenerateJWT(&domain.Voter{
		ID: "voter-1", NIM: "123", Email: "v@stu.pnj.ac.id", Role: "voter",
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+voterToken)
	w2 := httptest.NewRecorder()
	env.router.ServeHTTP(w2, req)
	assert.Equal(t, http.StatusForbidden, w2.Code)
}

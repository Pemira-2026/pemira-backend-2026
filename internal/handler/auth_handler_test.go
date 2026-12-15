package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"pemira-backend/internal/config"
	"pemira-backend/internal/database"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"
	"pemira-backend/internal/service"
	"pemira-backend/pkg/redis"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDevMockLoginWithoutNIM_RegistersDistinctVoters(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		ServerEnv:                "test",
		DBDriver:                 "sqlite",
		DBName:                   ":memory:",
		DBMaxOpenConns:           1,
		DBMaxIdleConns:           1,
		DBConnMaxLifetime:        0,
		CampusEmailDomain:        "stu.pnj.ac.id",
		VoterAutoRegister:        true,
		VoterAutoRegisterFaculty: "Teknik",
		VoterAutoRegisterMajor:   "Teknik Informatika dan Komputer",
	}

	db, err := database.Connect(cfg)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(db))

	voterRepo := repository.NewVoterRepository(db)
	authSvc := service.NewAuthService(voterRepo, &redis.RedisService{Client: nil}, cfg)
	authHandler := NewAuthHandler(authSvc, voterRepo, nil, cfg)

	r := gin.New()
	r.POST("/auth/mock-login", authHandler.DevMockLogin)

	doLogin := func(email string) *httptest.ResponseRecorder {
		body := bytes.NewBuffer([]byte(`{"email":"` + email + `"}`))
		req := httptest.NewRequest(http.MethodPost, "/auth/mock-login", body)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// Dua email kampus berbeda harus jadi dua baris DPT berbeda.
	w1 := doLogin("andi.pratama@stu.pnj.ac.id")
	require.Equal(t, http.StatusOK, w1.Code)

	w2 := doLogin("budi.santoso@stu.pnj.ac.id")
	require.Equal(t, http.StatusOK, w2.Code)

	var voters []domain.Voter
	require.NoError(t, db.Find(&voters).Error)
	require.Len(t, voters, 2)

	var total, voted int64
	require.NoError(t, db.Model(&domain.Voter{}).Count(&total).Error)
	require.NoError(t, db.Model(&domain.Voter{}).Where("has_voted = ?", true).Count(&voted).Error)
	assert.Equal(t, int64(2), total)
	assert.Equal(t, int64(0), voted)

	// Login ulang email yang sama tidak menambah baris baru.
	w3 := doLogin("andi.pratama@stu.pnj.ac.id")
	require.Equal(t, http.StatusOK, w3.Code)

	require.NoError(t, db.Find(&voters).Error)
	assert.Len(t, voters, 2)
}

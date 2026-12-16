package handler

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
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
	"gorm.io/gorm"
)

// dptTestEnv adalah bundel seluruh dependensi yang dibutuhkan untuk menguji
// endpoint manajemen DPT lewat HTTP (bukan memanggil handler langsung), agar
// middleware autentikasi & role guard ikut teruji.
type dptTestEnv struct {
	router     *gin.Engine
	db         *gorm.DB
	handler    *AdminHandler
	cfg        *config.Config
	voterToken string
	adminToken string
}

// setupDPTAdminTest membangun router dengan seluruh 8 endpoint DPT
// (dengan proteksi role admin/kpu/bawaslu), lalu membuat token JWT untuk
// role 'voter' dan role 'admin'.
func setupDPTAdminTest(t *testing.T) *dptTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{
		ServerEnv:          "test",
		DBDriver:           "sqlite",
		DBName:             ":memory:",
		DBMaxOpenConns:     1,
		DBMaxIdleConns:     1,
		DBConnMaxLifetime:  1 * time.Minute,
		CampusEmailDomain:  "stu.pnj.ac.id",
		JWTSecret:          "test-jwt-secret-long-enough-32-chars!!",
		KPUMasterSecret:    "kpu-secret-test-12345",
		BawasluAuditSecret: "bawaslu-secret-test-12345",
	}

	db, err := database.Connect(cfg)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(db))

	voterRepo := repository.NewVoterRepository(db)
	ballotRepo := repository.NewBallotRepository(db)
	auditRepo := repository.NewAuditRepository(db)

	voterService := service.NewVoterService(cfg, voterRepo, nil)
	adminHandler := NewAdminHandler(voterRepo, ballotRepo, auditRepo, &redis.RedisService{Client: nil}, cfg, voterService)

	authService := service.NewAuthService(voterRepo, &redis.RedisService{Client: nil}, cfg)

	voterToken, err := authService.GenerateJWT(&domain.Voter{
		ID: "voter-uji", NIM: "9900000001", Email: "voter.uji@stu.pnj.ac.id", Role: "voter",
	})
	require.NoError(t, err)

	adminToken, err := authService.GenerateJWT(&domain.Voter{
		ID: "admin-uji", NIM: "9900000002", Email: "admin.uji@stu.pnj.ac.id", Role: "admin",
	})
	require.NoError(t, err)

	r := gin.New()
	dpt := r.Group("/api/v1/admin/voters")
	readGuard := middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu")
	writeGuard := middleware.AuthMiddleware(authService, "admin", "kpu")
	dpt.GET("", readGuard, adminHandler.ListVoters)
	dpt.GET("/stats", readGuard, adminHandler.GetDptStats)
	dpt.POST("", writeGuard, adminHandler.CreateVoter)
	dpt.POST("/batch", writeGuard, adminHandler.BatchImportVoters)
	dpt.PUT("/:id", writeGuard, adminHandler.UpdateVoter)
	dpt.DELETE("/:id", writeGuard, adminHandler.DeleteVoter)
	dpt.POST("/:id/resend", writeGuard, adminHandler.ResendNotification)
	dpt.POST("/resend-all", writeGuard, adminHandler.ResendAllPending)

	return &dptTestEnv{
		router:     r,
		db:         db,
		handler:    adminHandler,
		cfg:        cfg,
		voterToken: voterToken,
		adminToken: adminToken,
	}
}

// doRequest menjalankan request ke router dengan token opsional.
func (e *dptTestEnv) doRequest(t *testing.T, method, path, token string, body []byte, contentType string) *httptest.ResponseRecorder {
	t.Helper()

	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}

	req := httptest.NewRequest(method, path, reader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	return w
}

// TestEndpointDPTMenolakTanpaToken memastikan setiap endpoint DPT menolak
// request tanpa Authorization header dengan 401. Tanpa ini, halaman DPT
// di pemira-admin bisa dieksploitasi tanpa login sama sekali.
func TestEndpointDPTMenolakTanpaToken(t *testing.T) {
	env := setupDPTAdminTest(t)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/admin/voters"},
		{http.MethodGet, "/api/v1/admin/voters/stats"},
		{http.MethodPost, "/api/v1/admin/voters"},
		{http.MethodPost, "/api/v1/admin/voters/batch"},
		{http.MethodPut, "/api/v1/admin/voters/abc"},
		{http.MethodDelete, "/api/v1/admin/voters/abc"},
		{http.MethodPost, "/api/v1/admin/voters/abc/resend"},
		{http.MethodPost, "/api/v1/admin/voters/resend-all"},
	}

	for _, ep := range endpoints {
		w := env.doRequest(t, ep.method, ep.path, "", nil, "")
		assert.Equal(t, http.StatusUnauthorized, w.Code,
			"%s %s harus menolak request tanpa token", ep.method, ep.path)
	}
}

// TestEndpointDPTMenolakRoleVoter memastikan pemilih biasa (role 'voter')
// tidak bisa menyentuh endpoint DPT. Inilah pagar masalah yang menjaga
// data identitas mahasiswa dari manipulasi oleh pihak yang sudah login.
func TestEndpointDPTMenolakRoleVoter(t *testing.T) {
	env := setupDPTAdminTest(t)

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/admin/voters"},
		{http.MethodGet, "/api/v1/admin/voters/stats"},
		{http.MethodPost, "/api/v1/admin/voters"},
		{http.MethodPost, "/api/v1/admin/voters/batch"},
		{http.MethodPut, "/api/v1/admin/voters/abc"},
		{http.MethodDelete, "/api/v1/admin/voters/abc"},
		{http.MethodPost, "/api/v1/admin/voters/abc/resend"},
		{http.MethodPost, "/api/v1/admin/voters/resend-all"},
	}

	for _, ep := range endpoints {
		w := env.doRequest(t, ep.method, ep.path, env.voterToken, nil, "")
		assert.Equal(t, http.StatusForbidden, w.Code,
			"%s %s harus menolak role voter", ep.method, ep.path)
	}
}

// TestCreateVoterBerhasilDanDicatatDiAuditLog memverifikasi alur tambah
// pemilih tunggal: data tersimpan, notify status 'pending', dan mutasi
// tercatat di audit log.
func TestCreateVoterBerhasilDanDicatatDiAuditLog(t *testing.T) {
	env := setupDPTAdminTest(t)

	payload := map[string]any{
		"nim":        "9900000010",
		"name":       "Siti Uji Admin",
		"email":      "siti.uji.admin@stu.pnj.ac.id",
		"faculty":    "Teknik Informatika dan Komputer",
		"major":      "Teknik Informatika",
		"generation": 2026,
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)

	w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters", env.adminToken, body, "application/json")
	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var resp struct {
		Message string `json:"message"`
		Voter   struct {
			ID           string `json:"id"`
			NotifyStatus string `json:"notifyStatus"`
		} `json:"voter"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.Voter.ID)
	assert.Equal(t, "pending", resp.Voter.NotifyStatus)

	// Data harus benar-benar tersimpan di database.
	var saved domain.Voter
	require.NoError(t, env.db.First(&saved, "id = ?", resp.Voter.ID).Error)
	assert.Equal(t, "9900000010", saved.NIM)
	assert.Equal(t, "siti.uji.admin@stu.pnj.ac.id", saved.Email)

	// Mutasi harus tercatat di audit log.
	var auditCount int64
	require.NoError(t, env.db.Model(&domain.AuditLog{}).
		Where("action = ?", "DPT_VOTER_CREATE").Count(&auditCount).Error)
	assert.Equal(t, int64(1), auditCount)
}

// TestCreateVoterMenolakEmailDiLuarDomainKampus memverifikasi proteksi
// identitas: email di luar domain kampus ditolak, karena DPT dicocokkan
// dengan akun Google SSO Campus.
func TestCreateVoterMenolakEmailDiLuarDomainKampus(t *testing.T) {
	env := setupDPTAdminTest(t)

	payload := map[string]any{
		"nim":   "9900000011",
		"name":  "Orang Luar",
		"email": "orang.luar@gmail.com",
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)

	w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters", env.adminToken, body, "application/json")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Data yang ditolak tidak boleh tersimpan.
	var count int64
	require.NoError(t, env.db.Model(&domain.Voter{}).Where("nim = ?", "9900000011").Count(&count).Error)
	assert.Equal(t, int64(0), count)
}

// TestBatchImportCSVIdempoten memverifikasi bahwa import CSV yang sama dua
// kali hanya memasukkan data sekali. Import ulang DPT final adalah skenario
// yang sangat mungkin terjadi (admin salah klik), dan harus aman.
func TestBatchImportCSVIdempoten(t *testing.T) {
	env := setupDPTAdminTest(t)

	csvContent := `nim,name,email,faculty,major,generation
9900000020,Budi Import,budi.import@stu.pnj.ac.id,FTIK,Informatika,2026
9900000021,Siti Import,siti.import@stu.pnj.ac.id,FTIK,Sistem Informasi,2026
`

	buildUpload := func() (*bytes.Buffer, string) {
		body := &bytes.Buffer{}
		w := multipart.NewWriter(body)
		part, err := w.CreateFormFile("file", "dpt.csv")
		require.NoError(t, err)
		_, err = part.Write([]byte(csvContent))
		require.NoError(t, err)
		require.NoError(t, w.Close())
		return body, w.FormDataContentType()
	}

	body, contentType := buildUpload()
	w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters/batch", env.adminToken, body.Bytes(), contentType)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var first service.BatchImportResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &first))
	assert.Equal(t, 2, first.TotalProcessed)
	assert.Equal(t, 2, first.Imported)
	assert.Equal(t, 0, first.Skipped)

	// Import ulang berkas yang sama: tidak boleh ada duplikat.
	body, contentType = buildUpload()
	w = env.doRequest(t, http.MethodPost, "/api/v1/admin/voters/batch", env.adminToken, body.Bytes(), contentType)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var second service.BatchImportResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &second))
	assert.Equal(t, 2, second.TotalProcessed)
	assert.Equal(t, 0, second.Imported)
	assert.Equal(t, 2, second.Skipped)

	var voterCount int64
	require.NoError(t, env.db.Model(&domain.Voter{}).Count(&voterCount).Error)
	assert.Equal(t, int64(2), voterCount)
}

// TestBatchImportCSVMenolakEmailDiLuarDomainKampus memastikan baris yang
// emailnya salah domain DILEWATI tanpa menggagalkan baris lain yang valid,
// dan alasannya dilaporkan dalam Errors.
func TestBatchImportCSVMenolakEmailDiLuarDomainKampus(t *testing.T) {
	env := setupDPTAdminTest(t)

	csvContent := `nim,name,email,faculty,major,generation
9900000030,Valid Valid,valid.pakai@stu.pnj.ac.id,FTIK,Informatika,2026
9900000031,Tidak Valid,tidak.valid@gmail.com,FTIK,Informatika,2026
`

	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	part, err := mw.CreateFormFile("file", "dpt.csv")
	require.NoError(t, err)
	_, err = part.Write([]byte(csvContent))
	require.NoError(t, err)
	require.NoError(t, mw.Close())

	w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters/batch", env.adminToken, body.Bytes(), mw.FormDataContentType())
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var result service.BatchImportResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	assert.Equal(t, 2, result.TotalProcessed)
	assert.Equal(t, 1, result.Imported)
	assert.Equal(t, 1, result.Skipped)
	require.Len(t, result.Errors, 1)
	assert.Contains(t, result.Errors[0], "Baris 2")
}

// TestListVotersDanStats memverifikasi endpoint baca: paginasi, pencarian,
// dan ringkasan statistik DPT.
func TestListVotersDanStats(t *testing.T) {
	env := setupDPTAdminTest(t)

	for i, nim := range []string{"9900000040", "9900000041", "9900000042"} {
		payload := map[string]any{
			"nim":   nim,
			"name":  "Pemilih Statistik",
			"email": "pemilih.statistik" + string(rune('a'+i)) + "@stu.pnj.ac.id",
		}
		body, err := json.Marshal(payload)
		require.NoError(t, err)
		w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters", env.adminToken, body, "application/json")
		require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())
	}

	w := env.doRequest(t, http.MethodGet, "/api/v1/admin/voters?page=1&limit=2", env.adminToken, nil, "")
	require.Equal(t, http.StatusOK, w.Code)

	var list struct {
		Voters []domain.Voter `json:"voters"`
		Total  int64          `json:"total"`
		Page   int            `json:"page"`
		Limit  int            `json:"limit"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Equal(t, int64(3), list.Total)
	assert.Equal(t, 1, list.Page)
	assert.Equal(t, 2, list.Limit)
	assert.Len(t, list.Voters, 2)

	// Pencarian harus menyaring hasil.
	w = env.doRequest(t, http.MethodGet, "/api/v1/admin/voters?search=9900000041", env.adminToken, nil, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Equal(t, int64(1), list.Total)
	require.Len(t, list.Voters, 1)
	assert.Equal(t, "9900000041", list.Voters[0].NIM)

	// Statistik harus mencerminkan jumlah DPT.
	w = env.doRequest(t, http.MethodGet, "/api/v1/admin/voters/stats", env.adminToken, nil, "")
	require.Equal(t, http.StatusOK, w.Code)

	var stats service.DptStatsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stats))
	assert.Equal(t, int64(3), stats.TotalVoters)
	assert.Equal(t, int64(0), stats.VotedCount)
}

// TestDeleteVoterTerlindungiJikaSudahVoting memverifikasi guard yang
// Terlindungi: pemilih yang sudah memberikan suara tidak boleh dihapus dari DPT,
// karena pemungutan suara bersifat zero-linkability dan tidak boleh bisa
// "dibatalkan" dengan menghapus baris DPT.
func TestDeleteVoterTerlindungiJikaSudahVoting(t *testing.T) {
	env := setupDPTAdminTest(t)

	payload := map[string]any{
		"nim":   "9900000050",
		"name":  "Pemilih Sudah Coblos",
		"email": "sudah.coblos@stu.pnj.ac.id",
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters", env.adminToken, body, "application/json")
	require.Equal(t, http.StatusCreated, w.Code)

	var created struct {
		Voter struct {
			ID string `json:"id"`
		} `json:"voter"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	require.NoError(t, env.db.Model(&domain.Voter{}).
		Where("id = ?", created.Voter.ID).Update("has_voted", true).Error)

	w = env.doRequest(t, http.MethodDelete, "/api/v1/admin/voters/"+created.Voter.ID, env.adminToken, nil, "")
	assert.Equal(t, http.StatusForbidden, w.Code)

	var count int64
	require.NoError(t, env.db.Model(&domain.Voter{}).Where("id = ?", created.Voter.ID).Count(&count).Error)
	assert.Equal(t, int64(1), count, "pemilih yang sudah coblos tidak boleh dihapus")
}

// TestResendNotificationMengembalikanStatusPending memverifikasi endpoint
// resend: status notifikasi dikembalikan ke 'pending' supaya worker
// mengirim ulang, dan pemanggil tetap butuh role admin/kpu.
func TestResendNotificationMengembalikanStatusPending(t *testing.T) {
	env := setupDPTAdminTest(t)

	payload := map[string]any{
		"nim":   "9900000060",
		"name":  "Pemilih Resend",
		"email": "pemilih.resend@stu.pnj.ac.id",
	}
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters", env.adminToken, body, "application/json")
	require.Equal(t, http.StatusCreated, w.Code)

	var created struct {
		Voter struct {
			ID string `json:"id"`
		} `json:"voter"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))

	require.NoError(t, env.db.Model(&domain.Voter{}).
		Where("id = ?", created.Voter.ID).Update("notify_status", "failed").Error)

	w = env.doRequest(t, http.MethodPost, "/api/v1/admin/voters/"+created.Voter.ID+"/resend", env.adminToken, nil, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated domain.Voter
	require.NoError(t, env.db.First(&updated, "id = ?", created.Voter.ID).Error)
	assert.Equal(t, "pending", updated.NotifyStatus)
}

// TestBatchImportMenolakFormatTidakDidukung memastikan request tanpa file
// CSV dan tanpa payload JSON ditolak dengan 400 beserta pesan yang jelas.
func TestBatchImportMenolakFormatTidakDidukung(t *testing.T) {
	env := setupDPTAdminTest(t)

	payload := []byte(`{"bukan": "voters"}`)
	w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters/batch", env.adminToken, payload, "application/json")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "CSV")
}

// TestBatchImportVotersRejectsOversizedUpload memastikan unggahan CSV melebihi
// batas 5 MB ditolak dengan HTTP 413 Request Entity Too Large.
func TestBatchImportVotersRejectsOversizedUpload(t *testing.T) {
	env := setupDPTAdminTest(t)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "oversized.csv")
	require.NoError(t, err)

	oversizedPayload := bytes.Repeat([]byte("a"), (5<<20)+1024)
	_, err = part.Write(oversizedPayload)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	w := env.doRequest(t, http.MethodPost, "/api/v1/admin/voters/batch", env.adminToken, body.Bytes(), writer.FormDataContentType())
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code, "body: %s", w.Body.String())
}

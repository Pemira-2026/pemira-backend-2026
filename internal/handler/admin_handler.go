package handler

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"pemira-backend/internal/config"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"
	"pemira-backend/internal/service"
	"pemira-backend/pkg/redis"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type AdminHandler struct {
	voterRepo    repository.VoterRepository
	ballotRepo   repository.BallotRepository
	auditRepo    repository.AuditRepository
	redisService *redis.RedisService
	cfg          *config.Config
	voterService service.VoterService
}

func NewAdminHandler(
	voterRepo repository.VoterRepository,
	ballotRepo repository.BallotRepository,
	auditRepo repository.AuditRepository,
	redisService *redis.RedisService,
	cfg *config.Config,
	voterService service.VoterService,
) *AdminHandler {
	return &AdminHandler{
		voterRepo:    voterRepo,
		ballotRepo:   ballotRepo,
		auditRepo:    auditRepo,
		redisService: redisService,
		cfg:          cfg,
		voterService: voterService,
	}
}

// GetTurnout mengembalikan statistik partisipasi pemilih real-time (tanpa membocorkan perolehan suara)
func (h *AdminHandler) GetTurnout(c *gin.Context) {
	total, voted, err := h.voterRepo.GetTurnoutStats()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal membaca statistik kehadiran pemilih"})
		return
	}

	percentage := 0.0
	if total > 0 {
		percentage = (float64(voted) / float64(total)) * 100.0
	}

	c.JSON(http.StatusOK, gin.H{
		"totalVoters": total,
		"votedCount":  voted,
		"notVoted":    total - voted,
		"percentage":  percentage,
		"timestamp":   time.Now().Format(time.RFC3339),
	})
}

// GetTallyResults membongkar kotak suara dan menghitung rekapitulasi perolehan suara.
// DILINDUNGI FAIL-CLOSED TIME-LOCK & DUAL-CONTROL QUORUM SECRET (KPU + BAWASLU)
func (h *AdminHandler) GetTallyResults(c *gin.Context) {
	actorID := "anonymous"
	actorRole := "unknown"
	if claims, exists := c.Get("claims"); exists {
		if jwtClaims, ok := claims.(*service.JWTClaims); ok {
			actorID = jwtClaims.VoterID
			actorRole = jwtClaims.Role
		}
	}

	// 1. Verifikasi Batas Waktu Pemilihan (FAIL-CLOSED Time-Lock)
	electionCfg, err := h.auditRepo.GetElectionConfig()
	if err != nil || electionCfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Gagal membaca konfigurasi jendela pemilu. Rekapitulasi suara dikunci demi keamanan.",
		})
		return
	}
	if time.Now().Before(electionCfg.EndTime) {
		c.JSON(http.StatusForbidden, gin.H{
			"error":     "QUARANTINED: Rekapitulasi suara masih dikarantina. Kotak suara baru dapat dibuka setelah waktu pemilihan resmi berakhir (" + electionCfg.EndTime.Format(time.RFC3339) + ").",
			"timeValid": false,
		})
		return
	}

	// 2. Verifikasi Dual-Control Quorum Secret menggunakan Constant-Time Comparison
	kpuSecret := c.GetHeader("x-kpu-secret-key")
	bawasluSecret := c.GetHeader("x-bawaslu-secret-key")

	if kpuSecret == "" || bawasluSecret == "" {
		_ = h.auditRepo.LogAction(&domain.AuditLog{
			ActorID:   actorID,
			ActorRole: actorRole,
			Action:    "TALLY_QUORUM_FAILED",
			IPAddress: c.ClientIP(),
			UserAgent: c.Request.UserAgent(),
			Payload:   `{"reason":"missing quorum headers"}`,
			CreatedAt: time.Now(),
		})
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": "Diperlukan otorisasi Quorum Ganda (Header 'x-kpu-secret-key' dan 'x-bawaslu-secret-key' wajib disertakan).",
		})
		return
	}

	kpuMatch := subtle.ConstantTimeCompare([]byte(kpuSecret), []byte(h.cfg.KPUMasterSecret)) == 1
	bawasluMatch := subtle.ConstantTimeCompare([]byte(bawasluSecret), []byte(h.cfg.BawasluAuditSecret)) == 1

	if !kpuMatch || !bawasluMatch {
		_ = h.auditRepo.LogAction(&domain.AuditLog{
			ActorID:   actorID,
			ActorRole: actorRole,
			Action:    "TALLY_QUORUM_FAILED",
			IPAddress: c.ClientIP(),
			UserAgent: c.Request.UserAgent(),
			Payload:   `{"reason":"quorum key mismatch"}`,
			CreatedAt: time.Now(),
		})
		c.JSON(http.StatusUnauthorized, gin.H{
			"error": "Kunci Quorum KPU atau Bawaslu tidak cocok.",
		})
		return
	}

	// 3. Eksekusi Rekapitulasi Tally
	results, err := h.ballotRepo.GetTallyResults()
	if err != nil {
		log.Printf("[ADMIN] GetTallyResults failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal melakukan tally suara"})
		return
	}

	// 4. Hitung Percentage per ChairID
	chairTotals := make(map[uint]int64)
	for _, r := range results {
		chairTotals[r.ChairID] += r.TotalVotes
	}

	for i := range results {
		tot := chairTotals[results[i].ChairID]
		if tot > 0 {
			results[i].Percentage = math.Round((float64(results[i].TotalVotes)/float64(tot))*10000) / 100
		} else {
			results[i].Percentage = 0.0
		}
	}

	// 5. Catat Audit Log Pembukaan Sukses
	_ = h.auditRepo.LogAction(&domain.AuditLog{
		ActorID:   actorID,
		ActorRole: actorRole,
		Action:    "TALLY_UNLOCKED",
		IPAddress: c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		Payload:   fmt.Sprintf(`{"chairs_count":%d,"total_results":%d}`, len(chairTotals), len(results)),
		CreatedAt: time.Now(),
	})

	c.JSON(http.StatusOK, gin.H{
		"success":    true,
		"status":     "QUORUM_UNLOCKED",
		"tally":      results,
		"unlockedAt": time.Now().Format(time.RFC3339),
	})
}

// GetAuditLogs mengembalikan riwayat jejak audit aktivitas panitia
func (h *AdminHandler) GetAuditLogs(c *gin.Context) {
	logs, err := h.auditRepo.GetRecentLogs(100)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal mengambil log audit"})
		return
	}
	c.JSON(http.StatusOK, logs)
}

// GetElectionConfig mengembalikan konfigurasi jadwal pemilu untuk panel admin.
func (h *AdminHandler) GetElectionConfig(c *gin.Context) {
	cfg, err := h.auditRepo.GetElectionConfig()
	if err != nil || cfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal membaca konfigurasi pemilu"})
		return
	}
	c.JSON(http.StatusOK, cfg)
}

// UpdateElectionConfig memperbarui jadwal pemilu dan emergency pause.
// Hanya role admin yang boleh memanggil endpoint ini (dipasang di router).
// Setelah update, seluruh cache konfigurasi & kandidat diinvalidasi agar
// perubahan langsung terlihat oleh bilik suara.
func (h *AdminHandler) UpdateElectionConfig(c *gin.Context) {
	var req struct {
		Title             *string `json:"title"`
		StartTimeRFC3339  *string `json:"startTime"`
		EndTimeRFC3339    *string `json:"endTime"`
		IsEmergencyPaused *bool   `json:"isEmergencyPaused"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Payload tidak valid: " + err.Error()})
		return
	}

	cfg, err := h.auditRepo.GetElectionConfig()
	if err != nil || cfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal membaca ElectionConfig dari database"})
		return
	}

	changed := make([]string, 0, 4)
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Title tidak boleh kosong"})
			return
		}
		cfg.Title = title
		changed = append(changed, "title")
	}
	if req.StartTimeRFC3339 != nil && strings.TrimSpace(*req.StartTimeRFC3339) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.StartTimeRFC3339))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Format startTime tidak valid (gunakan RFC3339): " + err.Error()})
			return
		}
		cfg.StartTime = t
		changed = append(changed, "startTime")
	}
	if req.EndTimeRFC3339 != nil && strings.TrimSpace(*req.EndTimeRFC3339) != "" {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(*req.EndTimeRFC3339))
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Format endTime tidak valid (gunakan RFC3339): " + err.Error()})
			return
		}
		cfg.EndTime = t
		changed = append(changed, "endTime")
	}
	if req.IsEmergencyPaused != nil {
		cfg.IsEmergencyPaused = *req.IsEmergencyPaused
		changed = append(changed, "isEmergencyPaused")
	}

	if len(changed) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Tidak ada perubahan yang dikirim"})
		return
	}
	if !cfg.StartTime.Before(cfg.EndTime) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "startTime harus lebih awal daripada endTime"})
		return
	}

	cfg.UpdatedAt = time.Now()
	if err := h.auditRepo.UpdateElectionConfig(cfg); err != nil {
		log.Printf("[ADMIN] UpdateElectionConfig failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal menyimpan perubahan ElectionConfig"})
		return
	}

	service.InvalidateElectionConfigCache(c.Request.Context(), h.redisService)

	actorID, actorRole := actorFromContext(c)
	_ = h.auditRepo.LogAction(&domain.AuditLog{
		ActorID:   actorID,
		ActorRole: actorRole,
		Action:    "CONFIG_CHANGE",
		IPAddress: c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		Payload:   fmt.Sprintf(`{"changed":%q}`, strings.Join(changed, ",")),
		CreatedAt: time.Now(),
	})

	c.JSON(http.StatusOK, cfg)
}

// InvalidateCache menghapus cache konfigurasi/kandidat secara manual setelah
// perubahan data dilakukan di luar API (misalnya seeding terkontrol).
func (h *AdminHandler) InvalidateCache(c *gin.Context) {
	service.InvalidateAllElectionCaches(c.Request.Context(), h.redisService)

	actorID, actorRole := actorFromContext(c)
	_ = h.auditRepo.LogAction(&domain.AuditLog{
		ActorID:   actorID,
		ActorRole: actorRole,
		Action:    "CACHE_INVALIDATE",
		IPAddress: c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		CreatedAt: time.Now(),
	})

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "Cache konfigurasi & kandidat berhasil diinvalidasi"})
}

func actorFromContext(c *gin.Context) (string, string) {
	if claims, exists := c.Get("claims"); exists {
		if jwtClaims, ok := claims.(*service.JWTClaims); ok {
			return jwtClaims.VoterID, jwtClaims.Role
		}
	}
	return "unknown", "unknown"
}

// logAudit mencatat jejak audit untuk mutasi data DPT. Kegagalan menulis log
// tidak boleh menggagalkan operasi bisnis, namun tetap dilaporkan di log server.
func (h *AdminHandler) logAudit(c *gin.Context, action, payload string) {
	actorID, actorRole := actorFromContext(c)
	if err := h.auditRepo.LogAction(&domain.AuditLog{
		ActorID:   actorID,
		ActorRole: actorRole,
		Action:    action,
		IPAddress: c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		Payload:   payload,
		CreatedAt: time.Now(),
	}); err != nil {
		log.Printf("[AUDIT] gagal menulis log %s: %v", action, err)
	}
}

// --- DPT & User Management Handlers ---

func (h *AdminHandler) ListVoters(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	search := c.Query("search")
	status := c.Query("status")

	voters, total, err := h.voterService.ListVoters(page, limit, search, status)
	if err != nil {
		log.Printf("[ADMIN] ListVoters failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal mengambil daftar pemilih"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"voters": voters,
		"total":  total,
		"page":   page,
		"limit":  limit,
	})
}

func (h *AdminHandler) GetDptStats(c *gin.Context) {
	stats, err := h.voterService.GetStats()
	if err != nil {
		log.Printf("[ADMIN] GetDptStats failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal mengambil statistik DPT"})
		return
	}
	c.JSON(http.StatusOK, stats)
}

func (h *AdminHandler) CreateVoter(c *gin.Context) {
	var req service.CreateVoterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Format data tidak valid: " + err.Error()})
		return
	}

	voter, err := h.voterService.CreateVoter(req)
	if err != nil {
		if errors.Is(err, service.ErrDuplicateNIM) || errors.Is(err, service.ErrDuplicateEmail) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	h.logAudit(c, "DPT_VOTER_CREATE", fmt.Sprintf(`{"nim":%q,"email":%q}`, req.NIM, req.Email))

	c.JSON(http.StatusCreated, gin.H{
		"message": "Pemilih berhasil didaftarkan ke DPT",
		"voter":   voter,
	})
}

const maxBatchImportBytes int64 = 5 << 20 // 5 MB

func (h *AdminHandler) BatchImportVoters(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBatchImportBytes)

	file, err := c.FormFile("file")
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Ukuran file terlalu besar (maksimal 5 MB)"})
			return
		}
	} else {
		if file.Size > maxBatchImportBytes {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Ukuran file terlalu besar (maksimal 5 MB)"})
			return
		}

		f, err := file.Open()
		if err != nil {
			log.Printf("[ADMIN] Gagal membuka file upload DPT: %v", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Gagal membuka file upload"})
			return
		}
		defer f.Close()

		result, err := h.voterService.BatchImportCSV(f)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		h.logAudit(c, "DPT_VOTER_IMPORT_CSV", fmt.Sprintf(`{"total":%d,"imported":%d,"skipped":%d,"file":%q}`,
			result.TotalProcessed, result.Imported, result.Skipped, file.Filename))
		c.JSON(http.StatusOK, result)
		return
	}

	var req struct {
		Voters []service.CreateVoterRequest `json:"voters"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Ukuran payload terlalu besar (maksimal 5 MB)"})
			return
		}
	} else if len(req.Voters) > 0 {
		result, err := h.voterService.BatchImportJSON(req.Voters)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		h.logAudit(c, "DPT_VOTER_IMPORT_JSON", fmt.Sprintf(`{"total":%d,"imported":%d,"skipped":%d}`,
			result.TotalProcessed, result.Imported, result.Skipped))
		c.JSON(http.StatusOK, result)
		return
	}

	c.JSON(http.StatusBadRequest, gin.H{"error": "Harap unggah file CSV ('file') atau kirim JSON 'voters'"})
}

func (h *AdminHandler) UpdateVoter(c *gin.Context) {
	id := c.Param("id")
	var req service.UpdateVoterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	voter, err := h.voterService.UpdateVoter(id, req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.logAudit(c, "DPT_VOTER_UPDATE", fmt.Sprintf(`{"voter_id":%q,"email":%q}`, id, req.Email))
	c.JSON(http.StatusOK, gin.H{"message": "Data pemilih berhasil diperbarui", "voter": voter})
}

func (h *AdminHandler) DeleteVoter(c *gin.Context) {
	id := c.Param("id")
	if err := h.voterService.DeleteVoter(id); err != nil {
		if errors.Is(err, service.ErrVoterAlreadyVoted) {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.logAudit(c, "DPT_VOTER_DELETE", fmt.Sprintf(`{"voter_id":%q}`, id))
	c.JSON(http.StatusOK, gin.H{"message": "Pemilih berhasil dihapus dari DPT"})
}

func (h *AdminHandler) ResendNotification(c *gin.Context) {
	id := c.Param("id")
	if err := h.voterService.ResendNotification(id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Antrean pengiriman ulang email notifikasi telah dijadwalkan"})
}

func (h *AdminHandler) ResendAllPending(c *gin.Context) {
	if err := h.voterService.ResendAllPending(); err != nil {
		log.Printf("[ADMIN] ResendAllPending failed: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal menjadwalkan pengiriman ulang antrean"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Batch pengiriman ulang antrean notifikasi telah dimulai"})
}

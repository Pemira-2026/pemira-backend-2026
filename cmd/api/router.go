package main

import (
	"time"

	"pemira-backend/internal/config"
	"pemira-backend/internal/handler"
	"pemira-backend/internal/middleware"
	"pemira-backend/internal/monitoring"
	"pemira-backend/internal/service"

	"github.com/gin-gonic/gin"
)

// routerDeps berisi seluruh dependensi yang dibutuhkan untuk mendaftarkan
// route HTTP. Dipisah dari main() agar pohon route dapat diuji tanpa
// menjalankan server (sangat penting: konflik route di gin hanya muncul
// saat registrasi, bukan saat compile).
type routerDeps struct {
	cfg              *config.Config
	authService      service.AuthService
	rateLimiter      *middleware.RateLimiter
	authHandler      *handler.AuthHandler
	voteHandler      *handler.VoteHandler
	candidateHandler *handler.CandidateHandler
	adminHandler     *handler.AdminHandler
	adminAuthHandler *handler.AdminAuthHandler
	healthHandler    *handler.HealthHandler
	metrics          *monitoring.Metrics
	metricsHandler   *handler.MetricsHandler
}

// setupRouter memasang seluruh middleware global dan route aplikasi.
func setupRouter(r *gin.Engine, deps routerDeps) {
	cfg := deps.cfg
	rateLimiter := deps.rateLimiter
	authService := deps.authService

	// Global hardening middleware.
	r.Use(middleware.SecurityHeaders(cfg))
	if cfg.MetricsEnabled {
		r.Use(deps.metrics.Middleware())
	}
	r.Use(middleware.SetupCORS(cfg))

	// Health Checks (Root Level)
	healthLimiter := rateLimiter.Limit("health", 120, time.Minute)
	r.GET("/health", healthLimiter, deps.healthHandler.CheckHealth)
	r.GET("/healthz", healthLimiter, deps.healthHandler.CheckHealth)
	r.GET("/health/liveness", healthLimiter, deps.healthHandler.LivenessProbe)
	r.GET("/health/readiness", healthLimiter, deps.healthHandler.ReadinessProbe)

	// Prometheus-compatible metrics (protect with METRICS_TOKEN in production).
	if cfg.MetricsEnabled {
		r.GET("/metrics", deps.metricsHandler.Serve)
	}

	// =========================================================================
	// ROUTE GROUP: API V1
	// =========================================================================
	v1 := r.Group("/api/v1")
	{
		v1.GET("/health", healthLimiter, deps.healthHandler.CheckHealth)

		// --- 1. Autentikasi Pemilih & SSO Kampus ---
		authRoutes := v1.Group("/auth")
		{
			authRoutes.GET("/google/login", rateLimiter.Limit("auth-google-login", 600, time.Minute), deps.authHandler.GoogleLogin)
			authRoutes.GET("/google/callback", rateLimiter.Limit("auth-google-callback", 600, time.Minute), deps.authHandler.GoogleCallback)
			if cfg.ServerEnv != "production" {
				authRoutes.POST("/mock-login", rateLimiter.Limit("auth-mock-login", 600, time.Minute), deps.authHandler.DevMockLogin) // Simulasi akun tanpa OAuth untuk dev
			}
			authRoutes.GET("/me", middleware.AuthMiddleware(authService), rateLimiter.LimitBy("auth-me", 60, time.Minute, middleware.VoterKey), deps.authHandler.GetMe)
		}

		// --- 2. Bilik Suara & Informasi Paslon ---
		boothRoutes := v1.Group("/booth")
		{
			boothRoutes.GET("/all-chairs", rateLimiter.Limit("booth-all-chairs", 1200, time.Minute), deps.candidateHandler.GetAllChairs)
			boothRoutes.GET("/candidates", middleware.AuthMiddleware(authService), rateLimiter.LimitBy("booth-candidates", 60, time.Minute, middleware.VoterKey), deps.candidateHandler.GetBoothCandidates)
		}

		// --- 3. Transaksi Surat Suara (Zero-Linkability) ---
		voteRoutes := v1.Group("/vote")
		{
			voteRoutes.POST("/submit",
				middleware.AuthMiddleware(authService),
				rateLimiter.LimitBy("vote-submit", 10, time.Minute, middleware.VoterKey),
				deps.voteHandler.SubmitVote,
			)
			voteRoutes.GET("/receipt/:code", rateLimiter.Limit("vote-receipt", 600, time.Minute), deps.voteHandler.VerifyReceipt)
		}

		// --- 4. Panel Admin & Rekapitulasi (KPU / Bawaslu / Saksi) ---
		adminRoutes := v1.Group("/admin")
		{
			adminAuthRoutes := adminRoutes.Group("/auth")
			{
				adminAuthRoutes.POST("/login", rateLimiter.Limit("admin-auth-login", 10, time.Minute), deps.adminAuthHandler.Login)
				adminAuthRoutes.GET("/me", middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu", "saksi"), rateLimiter.Limit("admin-auth-me", 60, time.Minute), deps.adminAuthHandler.Me)
			}

			adminRoutes.GET("/turnout", middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu", "saksi"), rateLimiter.Limit("admin-turnout", 60, time.Minute), deps.adminHandler.GetTurnout)
			adminRoutes.POST("/tally", middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu"), rateLimiter.Limit("admin-tally", 10, time.Minute), deps.adminHandler.GetTallyResults)
			adminRoutes.GET("/audit-logs", middleware.AuthMiddleware(authService, "admin", "bawaslu"), rateLimiter.Limit("admin-audit-logs", 30, time.Minute), deps.adminHandler.GetAuditLogs)
			adminRoutes.GET("/election-config", middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu"), rateLimiter.Limit("admin-config-read", 60, time.Minute), deps.adminHandler.GetElectionConfig)
			adminRoutes.PUT("/election-config", middleware.AuthMiddleware(authService, "admin"), rateLimiter.Limit("admin-config-write", 20, time.Minute), deps.adminHandler.UpdateElectionConfig)
			adminRoutes.POST("/cache/invalidate", middleware.AuthMiddleware(authService, "admin"), rateLimiter.Limit("admin-cache-invalidate", 10, time.Minute), deps.adminHandler.InvalidateCache)

			// --- 5. Manajemen DPT (Daftar Pemilih Tetap) & Notifikasi Email ---
			// Prefix path `voters` mengikuti kontrak frontend pemira-admin:
			//   GET    /admin/voters              -> daftar pemilih (paginated + search)
			//   GET    /admin/voters/stats        -> statistik DPT & status notifikasi
			//   POST   /admin/voters              -> tambah pemilih tunggal
			//   POST   /admin/voters/batch        -> import massal (CSV multipart atau JSON)
			//   PUT    /admin/voters/:id          -> ubah data pemilih
			//   DELETE /admin/voters/:id          -> hapus pemilih (diblokir bila sudah coblos)
			//   POST   /admin/voters/:id/resend   -> jadwalkan ulang email notifikasi
			//   POST   /admin/voters/resend-all   -> jadwalkan ulang seluruh antrean
			dptRoutes := v1.Group("/admin/voters")
			{
				dptRoutes.GET("", middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu"), rateLimiter.Limit("admin-dpt-list", 60, time.Minute), deps.adminHandler.ListVoters)
				dptRoutes.GET("/stats", middleware.AuthMiddleware(authService, "admin", "kpu", "bawaslu"), rateLimiter.Limit("admin-dpt-stats", 60, time.Minute), deps.adminHandler.GetDptStats)
				dptRoutes.POST("", middleware.AuthMiddleware(authService, "admin", "kpu"), rateLimiter.Limit("admin-dpt-create", 30, time.Minute), deps.adminHandler.CreateVoter)
				dptRoutes.POST("/batch", middleware.AuthMiddleware(authService, "admin", "kpu"), rateLimiter.Limit("admin-dpt-import", 5, time.Minute), deps.adminHandler.BatchImportVoters)
				dptRoutes.PUT("/:id", middleware.AuthMiddleware(authService, "admin", "kpu"), rateLimiter.Limit("admin-dpt-update", 30, time.Minute), deps.adminHandler.UpdateVoter)
				dptRoutes.DELETE("/:id", middleware.AuthMiddleware(authService, "admin", "kpu"), rateLimiter.Limit("admin-dpt-delete", 30, time.Minute), deps.adminHandler.DeleteVoter)
				dptRoutes.POST("/:id/resend", middleware.AuthMiddleware(authService, "admin", "kpu"), rateLimiter.Limit("admin-dpt-resend", 10, time.Minute), deps.adminHandler.ResendNotification)
				dptRoutes.POST("/resend-all", middleware.AuthMiddleware(authService, "admin", "kpu"), rateLimiter.Limit("admin-dpt-resend-all", 2, time.Minute), deps.adminHandler.ResendAllPending)
			}
		}
	}
}

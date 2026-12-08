package middleware

import (
	"pemira-backend/internal/config"
	"strings"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

func SetupCORS(cfg *config.Config) gin.HandlerFunc {
	corsConfig := cors.DefaultConfig()

	// Whitelist domain Voter Portal dan Admin Dashboard.
	// Origin localhost dev hanya diizinkan di luar production.
	var allowedOrigins []string
	seen := make(map[string]bool)
	addOrigin := func(origin string) {
		o := strings.TrimRight(strings.TrimSpace(origin), "/")
		if o != "" && !seen[o] {
			seen[o] = true
			allowedOrigins = append(allowedOrigins, o)
		}
	}

	if cfg.ServerEnv != "production" {
		for _, devOrigin := range []string{
			"http://localhost:5173",
			"http://127.0.0.1:5173",
			"http://localhost:5174",
			"http://127.0.0.1:5174",
			"http://localhost:3000",
			"http://127.0.0.1:3000",
		} {
			addOrigin(devOrigin)
		}
	}

	addOrigin(cfg.VoterFrontendURL)
	addOrigin(cfg.AdminFrontendURL)

	// Jika tidak ada origin yang dikonfigurasi (mis. mode test atau API-only tanpa frontend),
	// kembalikan middleware no-op agar gin-contrib/cors tidak panic ("all origins disabled").
	if len(allowedOrigins) == 0 {
		return func(c *gin.Context) {
			c.Next()
		}
	}

	corsConfig.AllowOrigins = allowedOrigins
	corsConfig.AllowCredentials = true
	corsConfig.AllowHeaders = []string{
		"Origin",
		"Content-Length",
		"Content-Type",
		"Authorization",
		"X-Requested-With",
		"x-kpu-secret-key",
		"x-bawaslu-secret-key",
	}
	corsConfig.AllowMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

	return cors.New(corsConfig)
}

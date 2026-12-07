package main

import (
	"testing"

	"pemira-backend/internal/config"
	"pemira-backend/internal/middleware"
	"pemira-backend/internal/monitoring"

	"github.com/gin-gonic/gin"
)

// buildTestRouter mendaftarkan seluruh route dengan handler kosong. Tujuannya
// bukan menguji logika handler, melainkan memastikan pohon route Gin valid
// (gin PANIC saat registrasi bila ada path yang konflik) dan kontrak path
// dengan frontend pemira-admin / pemira-frontend tidak bergeser.
func buildTestRouter(t *testing.T, serverEnv string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	r := gin.New()
	setupRouter(r, routerDeps{
		cfg:         &config.Config{ServerEnv: serverEnv},
		rateLimiter: middleware.NewRateLimiter(nil),
		metrics:     monitoring.NewMetrics(),
	})
	return r
}

func routeSet(r *gin.Engine) map[string]bool {
	routes := make(map[string]bool)
	for _, route := range r.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	return routes
}

// TestDPTRoutesRegistered guarding ke-8 endpoint manajemen DPT. Endpoint ini
// sudah punya handler + service, tetapi sempat TIDAK terdaftar di router
// sehingga seluruh halaman DPT di pemira-admin berakhir 404.
func TestDPTRoutesRegistered(t *testing.T) {
	routes := routeSet(buildTestRouter(t, "test"))

	expected := []string{
		"GET /api/v1/admin/voters",
		"GET /api/v1/admin/voters/stats",
		"POST /api/v1/admin/voters",
		"POST /api/v1/admin/voters/batch",
		"PUT /api/v1/admin/voters/:id",
		"DELETE /api/v1/admin/voters/:id",
		"POST /api/v1/admin/voters/:id/resend",
		"POST /api/v1/admin/voters/resend-all",
	}

	for _, route := range expected {
		if !routes[route] {
			t.Errorf("route wajib terdaftar tapi tidak ditemukan: %s", route)
		}
	}
}

// TestCoreRoutesRegistered menjaga agar refactor router tidak menyebabkan
// route inti (publik & pemilih) hilang.
func TestCoreRoutesRegistered(t *testing.T) {
	routes := routeSet(buildTestRouter(t, "test"))

	expected := []string{
		"GET /health",
		"GET /healthz",
		"GET /health/liveness",
		"GET /health/readiness",
		"GET /api/v1/health",
		"GET /api/v1/auth/google/login",
		"GET /api/v1/auth/google/callback",
		"GET /api/v1/auth/me",
		"GET /api/v1/booth/all-chairs",
		"GET /api/v1/booth/candidates",
		"POST /api/v1/vote/submit",
		"GET /api/v1/vote/receipt/:code",
		"POST /api/v1/admin/auth/login",
		"GET /api/v1/admin/auth/me",
		"GET /api/v1/admin/turnout",
		"POST /api/v1/admin/tally",
		"GET /api/v1/admin/audit-logs",
		"GET /api/v1/admin/election-config",
		"PUT /api/v1/admin/election-config",
		"POST /api/v1/admin/cache/invalidate",
	}

	for _, route := range expected {
		if !routes[route] {
			t.Errorf("route inti hilang: %s", route)
		}
	}
}

// TestMockLoginDisabledInProduction memastikan endpoint simulasi login
// development TIDAK tersedia di production (surface attack yang dapat
// dipakai untuk menimpa identitas pemilih).
func TestMockLoginDisabledInProduction(t *testing.T) {
	prodRoutes := routeSet(buildTestRouter(t, "production"))
	if prodRoutes["POST /api/v1/auth/mock-login"] {
		t.Error("endpoint mock-login tidak boleh terdaftar di production")
	}

	devRoutes := routeSet(buildTestRouter(t, "development"))
	if !devRoutes["POST /api/v1/auth/mock-login"] {
		t.Error("endpoint mock-login harus tetap tersedia di development")
	}
}

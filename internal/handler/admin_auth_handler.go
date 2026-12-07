package handler

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"
	"pemira-backend/internal/service"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// AdminAuthHandler menangani autentikasi panel admin untuk akun panitia (admin_users).
type AdminAuthHandler struct {
	adminRepo   repository.AdminRepository
	auditRepo   repository.AuditRepository
	authService service.AuthService
}

// NewAdminAuthHandler membuat instance AdminAuthHandler.
func NewAdminAuthHandler(
	adminRepo repository.AdminRepository,
	auditRepo repository.AuditRepository,
	authService service.AuthService,
) *AdminAuthHandler {
	return &AdminAuthHandler{
		adminRepo:   adminRepo,
		auditRepo:   auditRepo,
		authService: authService,
	}
}

type adminProfileDTO struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Role     string `json:"role"`
}

// Login memverifikasi kredensial admin_users dan menerbitkan JWT panitia.
func (h *AdminAuthHandler) Login(c *gin.Context) {
	var req struct {
		Username string `json:"username" binding:"required"`
		Password string `json:"password" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Username dan password wajib diisi"})
		return
	}

	identifier := strings.ToLower(strings.TrimSpace(req.Username))
	user, err := h.adminRepo.FindByUsernameOrEmail(identifier)
	if err != nil || user == nil {
		h.recordAuthAudit(c, "anonymous", "unknown", "ADMIN_LOGIN_FAILED", `{"reason":"user_not_found"}`)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Username atau password salah"})
		return
	}

	if !user.IsActive {
		h.recordAuthAudit(c, user.ID, user.Role, "ADMIN_LOGIN_BLOCKED", `{"reason":"inactive_account"}`)
		c.JSON(http.StatusForbidden, gin.H{"error": "Akun panitia dinonaktifkan"})
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		h.recordAuthAudit(c, user.ID, user.Role, "ADMIN_LOGIN_FAILED", `{"reason":"invalid_password"}`)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Username atau password salah"})
		return
	}

	switch user.Role {
	case "admin", "kpu", "bawaslu", "saksi":
	default:
		h.recordAuthAudit(c, user.ID, user.Role, "ADMIN_LOGIN_BLOCKED", `{"reason":"invalid_role"}`)
		c.JSON(http.StatusForbidden, gin.H{"error": "Role akun tidak berwenang mengakses panel admin"})
		return
	}

	token, err := h.authService.GenerateAdminJWT(user)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Gagal menerbitkan token sesi admin"})
		return
	}

	now := time.Now()
	_ = h.adminRepo.UpdateLastLogin(user.ID, now)
	h.recordAuthAudit(c, user.ID, user.Role, "ADMIN_LOGIN_SUCCESS", fmt.Sprintf(`{"username":%q}`, user.Username))

	c.JSON(http.StatusOK, gin.H{
		"token": token,
		"admin": adminProfileDTO{
			ID:       user.ID,
			Username: user.Username,
			Name:     user.FullName,
			Email:    user.Email,
			Role:     user.Role,
		},
	})
}

// Me mengembalikan profil akun admin yang sedang login berdasarkan JWT bearer.
func (h *AdminAuthHandler) Me(c *gin.Context) {
	claimsVal, exists := c.Get("claims")
	if !exists {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}
	claims, ok := claimsVal.(*service.JWTClaims)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Invalid session claims"})
		return
	}

	user, err := h.adminRepo.FindByID(claims.VoterID)
	if err != nil || user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Akun admin tidak ditemukan"})
		return
	}
	if !user.IsActive {
		c.JSON(http.StatusForbidden, gin.H{"error": "Akun panitia dinonaktifkan"})
		return
	}

	c.JSON(http.StatusOK, adminProfileDTO{
		ID:       user.ID,
		Username: user.Username,
		Name:     user.FullName,
		Email:    user.Email,
		Role:     user.Role,
	})
}

func (h *AdminAuthHandler) recordAuthAudit(c *gin.Context, actorID, actorRole, action, payload string) {
	if h.auditRepo == nil {
		return
	}
	_ = h.auditRepo.LogAction(&domain.AuditLog{
		ActorID:   actorID,
		ActorRole: actorRole,
		Action:    action,
		IPAddress: c.ClientIP(),
		UserAgent: c.Request.UserAgent(),
		Payload:   payload,
		CreatedAt: time.Now(),
	})
}

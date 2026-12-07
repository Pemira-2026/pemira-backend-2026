package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"pemira-backend/internal/config"
	"pemira-backend/internal/database"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// admin-user adalah utilitas CLI untuk membuat akun panel admin/panitia
// langsung di database production/staging tanpa menaruh kredensial di Git.
func main() {
	username := flag.String("username", "", "Username unik panitia (wajib)")
	email := flag.String("email", "", "Email resmi panitia (wajib)")
	fullName := flag.String("name", "", "Nama lengkap panitia (wajib)")
	role := flag.String("role", "kpu", "Role panitia: admin | kpu | bawaslu | saksi")
	password := flag.String("password", "", "Password akun (min 12 karakter; atau set ADMIN_PASSWORD)")
	flag.Parse()

	pw := *password
	if pw == "" {
		pw = os.Getenv("ADMIN_PASSWORD")
	}

	u := strings.ToLower(strings.TrimSpace(*username))
	e := strings.ToLower(strings.TrimSpace(*email))
	n := strings.TrimSpace(*fullName)
	r := strings.ToLower(strings.TrimSpace(*role))

	if u == "" || e == "" || n == "" || pw == "" {
		fmt.Fprintln(os.Stderr, "Pakai: admin-user -username <user> -email <email> -name <nama> -role <admin|kpu|bawaslu|saksi> -password <min-12-chars>")
		os.Exit(2)
	}
	if len(pw) < 12 {
		fmt.Fprintln(os.Stderr, "Error: password minimal 12 karakter")
		os.Exit(2)
	}
	switch r {
	case "admin", "kpu", "bawaslu", "saksi":
	default:
		fmt.Fprintf(os.Stderr, "Error: role %q tidak valid (pilih admin, kpu, bawaslu, atau saksi)\n", r)
		os.Exit(2)
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal memuat konfigurasi: %v\n", err)
		os.Exit(1)
	}
	db, err := database.Connect(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal konek database: %v\n", err)
		os.Exit(1)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Gagal hash password: %v\n", err)
		os.Exit(1)
	}

	repo := repository.NewAdminRepository(db)
	user := &domain.AdminUser{
		ID:           uuid.NewString(),
		Username:     u,
		Email:        e,
		PasswordHash: string(hash),
		FullName:     n,
		Role:         r,
		IsActive:     true,
	}
	if err := repo.Create(user); err != nil {
		fmt.Fprintf(os.Stderr, "Gagal menyimpan akun admin: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Akun admin berhasil dibuat: id=%s username=%s role=%s\n", user.ID, user.Username, user.Role)
}

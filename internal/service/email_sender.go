package service

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/smtp"
	"strings"
	"sync"
	"time"

	"pemira-backend/internal/config"
)

// EmailSender adalah interface pengirim email notifikasi DPT
type EmailSender interface {
	SendVoterNotification(toEmail, voterName, nim, faculty, major string) error
}

// NewEmailSender menginisialisasi provider email sesuai konfigurasi
func NewEmailSender(cfg *config.Config) EmailSender {
	switch strings.ToLower(cfg.EmailProvider) {
	case "resend":
		if cfg.ResendAPIKey != "" {
			log.Printf("[EMAIL] Menggunakan provider Resend API")
			return NewResendEmailSender(cfg)
		}
		log.Printf("[EMAIL] RESEND_API_KEY kosong, fallback ke SMTP / Mock")
	case "smtp":
		if cfg.SMTPHost != "" {
			log.Printf("[EMAIL] Menggunakan provider SMTP (%s:%s)", cfg.SMTPHost, cfg.SMTPPort)
			return NewSMTPEmailSender(cfg)
		}
		log.Printf("[EMAIL] SMTP_HOST kosong, fallback ke MockEmailSender")
	}

	log.Printf("[EMAIL] Menggunakan MockEmailSender (pengiriman simulasi di log)")
	return NewMockEmailSender()
}

// ==========================================
// 1. Mock Email Sender (untuk Dev & Test)
// ==========================================
// MockEmailSender merekam email yang "terkirim" tanpa benar-benar mengirim.
//
// Thread-safe: worker email berjalan di goroutine terpisah dari HTTP
// handler, sehingga slice di bawah diakses dari dua goroutine. Tanpa mutex,
// `go test -race` akan menandai data race.
type MockEmailSender struct {
	mu           sync.Mutex
	SentEmails   []map[string]string
	FailForEmail map[string]bool
}

func NewMockEmailSender() *MockEmailSender {
	return &MockEmailSender{
		SentEmails:   make([]map[string]string, 0),
		FailForEmail: make(map[string]bool),
	}
}

// FailNextSender adalah EmailSender yang selalu gagal. Dipakai untuk menguji
// jalur kegagalan pada worker (status notifikasi harus menjadi 'failed').
type FailNextSender struct {
	mu    sync.Mutex
	calls int
}

func (f *FailNextSender) SendVoterNotification(toEmail, voterName, nim, faculty, major string) error {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return errors.New("kegagalan pengiriman email yang disimulasikan")
}

// CallsCount mengembalikan jumlah pemanggilan yang sudah diproses.
func (f *FailNextSender) CallsCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// SetFailFor menetapkan email yang akan gagal dikirim (untuk menguji retry).
func (m *MockEmailSender) SetFailFor(email string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.FailForEmail[strings.ToLower(strings.TrimSpace(email))] = true
}

// SentCount mengembalikan jumlah email yang tercatat terkirim.
func (m *MockEmailSender) SentCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.SentEmails)
}

// Emails mengembalikan salinan daftar email yang terkirim.
func (m *MockEmailSender) Emails() []map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]map[string]string, len(m.SentEmails))
	copy(out, m.SentEmails)
	return out
}

func (m *MockEmailSender) SendVoterNotification(toEmail, voterName, nim, faculty, major string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.FailForEmail[strings.ToLower(strings.TrimSpace(toEmail))] {
		return fmt.Errorf("kegagalan pengiriman email yang disimulasikan ke %s", toEmail)
	}

	log.Printf("[MOCK-EMAIL] Mengirim notifikasi DPT ke %s (%s - %s) [%s/%s] SUCCESS", toEmail, voterName, nim, faculty, major)
	m.SentEmails = append(m.SentEmails, map[string]string{
		"to":      toEmail,
		"name":    voterName,
		"nim":     nim,
		"faculty": faculty,
		"major":   major,
		"time":    time.Now().Format(time.RFC3339),
	})
	return nil
}

// ==========================================
// 2. SMTP Email Sender (net/smtp + STARTTLS)
// ==========================================
type SMTPEmailSender struct {
	cfg *config.Config
}

func NewSMTPEmailSender(cfg *config.Config) *SMTPEmailSender {
	return &SMTPEmailSender{cfg: cfg}
}

func (s *SMTPEmailSender) SendVoterNotification(toEmail, voterName, nim, faculty, major string) error {
	subject := "[PEMIRA IKM PNJ] Anda Telah Terdaftar dalam Daftar Pemilih Tetap (DPT)"
	portalURL := s.cfg.VoterFrontendURL
	if portalURL == "" {
		portalURL = "http://localhost:5173"
	}

	bodyHTML := fmt.Sprintf(`<!DOCTYPE html>
<html>
<head>
<meta charset="UTF-8">
<style>
  body { font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; background-color: #f8fafc; color: #1e293b; margin: 0; padding: 24px; }
  .card { max-width: 600px; margin: 0 auto; background: #ffffff; border-radius: 16px; border: 2px solid #e2e8f0; overflow: hidden; box-shadow: 0 4px 6px -1px rgba(0,0,0,0.05); }
  .header { background: #173059; color: #ffffff; padding: 28px 24px; text-align: center; }
  .header h1 { margin: 0; font-size: 20px; font-weight: 800; letter-spacing: 0.5px; }
  .content { padding: 28px 24px; }
  .badge { display: inline-block; padding: 6px 14px; background: #ecfdf5; color: #047857; font-weight: 700; font-size: 13px; border-radius: 9999px; margin-bottom: 16px; border: 1px solid #a7f3d0; }
  .table-box { background: #f1f5f9; border-radius: 12px; padding: 16px; margin: 18px 0; }
  .row { display: flex; justify-content: space-between; padding: 8px 0; border-bottom: 1px solid #e2e8f0; font-size: 14px; }
  .row:last-child { border-bottom: none; }
  .label { color: #64748b; font-weight: 600; }
  .value { color: #0f172a; font-weight: 700; text-align: right; }
  .btn { display: inline-block; background: #0c7a87; color: #ffffff; text-decoration: none; padding: 14px 32px; border-radius: 12px; font-weight: 800; font-size: 15px; margin: 20px 0 10px 0; }
  .footer { background: #f8fafc; padding: 20px; text-align: center; font-size: 12px; color: #94a3b8; border-top: 1px solid #e2e8f0; }
</style>
</head>
<body>
  <div class="card">
    <div class="header">
      <h1>PEMIRA IKM PNJ</h1>
      <p style="margin: 6px 0 0 0; font-size: 13px; opacity: 0.9;">Komisi Pemilihan Umum Mahasiswa</p>
    </div>
    <div class="content">
      <div class="badge">STATUS: TERDAFTAR SEBAGAI PEMILIH TETAP</div>
      <p style="font-size: 15px; line-height: 1.6;">Halo <strong>%s</strong>,</p>
      <p style="font-size: 14px; line-height: 1.6; color: #334155;">Data Anda telah resmi diverifikasi oleh Panitia dan dimasukkan ke dalam <strong>Daftar Pemilih Tetap (DPT)</strong> Pemilihan Raya Mahasiswa.</p>
      
      <div class="table-box">
        <div class="row"><span class="label">Nama Lengkap</span><span class="value">%s</span></div>
        <div class="row"><span class="label">NIM</span><span class="value">%s</span></div>
        <div class="row"><span class="label">Fakultas / Jurusan</span><span class="value">%s / %s</span></div>
        <div class="row"><span class="label">Email Kampus</span><span class="value">%s</span></div>
      </div>

      <div style="text-align: center;">
        <a href="%s" class="btn">Akses Portal Pemira</a>
      </div>

      <p style="font-size: 13px; line-height: 1.5; color: #64748b; margin-top: 24px;">
        <strong>Petunjuk Login:</strong> Saat jadwal pemilihan dibuka, silakan masuk ke portal menggunakan tombol <em>"Masuk dengan Google SSO Kampus"</em> menggunakan akun email kampus ini. Sistem dilengkapi teknologi <em>Zero-Linkability</em> sehingga pilihan Anda 100%% rahasia.
      </p>
    </div>
    <div class="footer">
      Email ini dikirim secara otomatis oleh Sistem Pemira IKM PNJ.<br>Jangan membalas email ini secara langsung.
    </div>
  </div>
</body>
</html>`, voterName, voterName, nim, faculty, major, toEmail, portalURL)

	bodyText := fmt.Sprintf(`Halo %s,

Data Anda telah terdaftar dalam Daftar Pemilih Tetap (DPT) PEMIRA IKM PNJ.

Rincian Data DPT:
- Nama: %s
- NIM: %s
- Fakultas / Jurusan: %s / %s
- Email: %s

Silakan akses bilik suara pada jadwal yang telah ditentukan melalui portal resmi:
%s

Login menggunakan akun Google SSO Kampus Anda.
Pilihan Anda dilindungi dengan enkripsi Zero-Linkability (rahasia & bebas).

Salam,
Panitia Pemira IKM PNJ`, voterName, voterName, nim, faculty, major, toEmail, portalURL)

	from := s.cfg.EmailFrom
	if from == "" {
		from = "noreply@pemira.kampus.ac.id"
	}

	boundary := "==PEMIRA_MULTIPART_BOUNDARY=="
	headers := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", from, toEmail, subject, boundary)

	msg := headers +
		fmt.Sprintf("--%s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 7bit\r\n\r\n%s\r\n\r\n", boundary, bodyText) +
		fmt.Sprintf("--%s\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: 7bit\r\n\r\n%s\r\n\r\n", boundary, bodyHTML) +
		fmt.Sprintf("--%s--\r\n", boundary)

	addr := fmt.Sprintf("%s:%s", s.cfg.SMTPHost, s.cfg.SMTPPort)

	// Jika port 465 (SMTPS direct TLS)
	if s.cfg.SMTPPort == "465" {
		tlsconfig := &tls.Config{
			ServerName: s.cfg.SMTPHost,
		}
		conn, err := tls.Dial("tcp", addr, tlsconfig)
		if err != nil {
			return fmt.Errorf("failed to dial TLS: %w", err)
		}
		defer conn.Close()

		c, err := smtp.NewClient(conn, s.cfg.SMTPHost)
		if err != nil {
			return fmt.Errorf("failed to create smtp client: %w", err)
		}
		defer c.Close()

		if s.cfg.SMTPUser != "" {
			auth := smtp.PlainAuth("", s.cfg.SMTPUser, s.cfg.SMTPPass, s.cfg.SMTPHost)
			if err = c.Auth(auth); err != nil {
				return fmt.Errorf("smtp auth error: %w", err)
			}
		}

		if err = c.Mail(from); err != nil {
			return err
		}
		if err = c.Rcpt(toEmail); err != nil {
			return err
		}
		w, err := c.Data()
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(msg))
		if err != nil {
			return err
		}
		return w.Close()
	}

	// Port 587 atau default (STARTTLS)
	var auth smtp.Auth
	if s.cfg.SMTPUser != "" {
		auth = smtp.PlainAuth("", s.cfg.SMTPUser, s.cfg.SMTPPass, s.cfg.SMTPHost)
	}

	// Kirim via standard smtp dial
	host, _, _ := net.SplitHostPort(addr)
	if host == "" {
		host = s.cfg.SMTPHost
	}

	err := smtp.SendMail(addr, auth, from, []string{toEmail}, []byte(msg))
	if err != nil {
		return fmt.Errorf("smtp send error: %w", err)
	}

	return nil
}

// ==========================================
// 3. Resend API Email Sender
// ==========================================
type ResendEmailSender struct {
	cfg    *config.Config
	client *http.Client
}

func NewResendEmailSender(cfg *config.Config) *ResendEmailSender {
	return &ResendEmailSender{
		cfg:    cfg,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

type resendRequest struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	HTML    string   `json:"html"`
}

func (r *ResendEmailSender) SendVoterNotification(toEmail, voterName, nim, faculty, major string) error {
	subject := "[PEMIRA IKM PNJ] Anda Telah Terdaftar dalam Daftar Pemilih Tetap (DPT)"
	portalURL := r.cfg.VoterFrontendURL
	if portalURL == "" {
		portalURL = "http://localhost:5173"
	}
	bodyHTML := fmt.Sprintf(`<p>Halo <strong>%s</strong>,</p><p>Data Anda telah terdaftar di DPT Pemira IKM PNJ (NIM: %s, %s/%s).</p><p><a href="%s">Akses Portal Pemira</a></p>`, voterName, nim, faculty, major, portalURL)

	from := r.cfg.EmailFrom
	if from == "" {
		from = "PEMIRA <onboarding@resend.dev>"
	}

	reqBody := resendRequest{
		From:    from,
		To:      []string{toEmail},
		Subject: subject,
		HTML:    bodyHTML,
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	httpReq, err := http.NewRequest("POST", "https://api.resend.com/emails", bytes.NewBuffer(payload))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+r.cfg.ResendAPIKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := r.client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("resend api error status %d", resp.StatusCode)
	}
	return nil
}

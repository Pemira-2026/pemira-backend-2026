package worker

import (
	"context"
	"testing"
	"time"

	"pemira-backend/internal/config"
	"pemira-backend/internal/database"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"
	"pemira-backend/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupWorkerTestDB menyiapkan database in-memory + repository Voter.
func setupWorkerTestDB(t *testing.T) (*gorm.DB, repository.VoterRepository) {
	t.Helper()

	cfg := &config.Config{
		ServerEnv:            "test",
		DBDriver:             "sqlite",
		DBName:               ":memory:",
		DBMaxOpenConns:       1,
		DBMaxIdleConns:       1,
		CampusEmailDomain:    "stu.pnj.ac.id",
		EmailRateLimitPerSec: 1000, // percepat: jangan tunggu rate limit produksi
	}
	db, err := database.Connect(cfg)
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(db))

	return db, repository.NewVoterRepository(db)
}

// seedVoter membuat satu pemilih dengan status notifikasi tertentu.
func seedVoter(t *testing.T, repo repository.VoterRepository, id, nim, email, notifyStatus string) *domain.Voter {
	t.Helper()

	voter := &domain.Voter{
		ID:           id,
		NIM:          nim,
		FullName:     "Pemilih Uji " + id,
		Email:        email,
		Faculty:      "Teknik Informatika dan Komputer",
		Major:        "Teknik Informatika",
		Generation:   2026,
		Role:         "voter",
		HasVoted:     false,
		NotifyStatus: notifyStatus,
		CreatedAt:    time.Now(),
		UpdatedAt:    time.Now(),
	}
	require.NoError(t, repo.Create(voter))
	return voter
}

// waitForNotifyStatus menunggu sampai status notifikasi mencapai nilai target
// atau waktu habis. Worker berjalan di goroutine background, jadi status
// tidak berubah secara sinkron.
func waitForNotifyStatus(t *testing.T, repo repository.VoterRepository, voterID, want string) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		voter, err := repo.FindByID(voterID)
		require.NoError(t, err)
		if voter != nil && voter.NotifyStatus == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}

	voter, _ := repo.FindByID(voterID)
	got := "<voter tidak ditemukan>"
	if voter != nil {
		got = voter.NotifyStatus
	}
	t.Fatalf("status notifikasi tidak menjadi %q dalam 5 detik (terakhir: %s)", want, got)
}

// TestEmailWorker_MemprosesAntreanDanMenandaiSent memverifikasi bahwa
// elector yang dimasukkan ke antrean benar-benar menerima email notifikasi
// dan statusnya berubah menjadi 'sent' beserta waktu notifikasi terisi.
func TestEmailWorker_MemprosesAntreanDanMenandaiSent(t *testing.T) {
	_, repo := setupWorkerTestDB(t)
	sender := service.NewMockEmailSender()

	cfg := &config.Config{EmailRateLimitPerSec: 1000}
	w := NewEmailWorker(cfg, repo, sender)
	w.Start(context.Background())
	defer w.Stop()

	voter := seedVoter(t, repo, "voter-sent-1", "9900000001", "sent.satu@stu.pnj.ac.id", "pending")
	w.Enqueue(voter.ID)

	waitForNotifyStatus(t, repo, voter.ID, "sent")

	assert.Equal(t, 1, sender.SentCount())
	emails := sender.Emails()
	require.Len(t, emails, 1)
	assert.Equal(t, "sent.satu@stu.pnj.ac.id", emails[0]["to"])
	assert.Equal(t, voter.NIM, emails[0]["nim"])

	// NotifiedAt harus terisi setelah email berhasil dikirim.
	updated, err := repo.FindByID(voter.ID)
	require.NoError(t, err)
	require.NotNil(t, updated.NotifiedAt, "NotifiedAt harus terisi saat email terkirim")
}

// TestEmailWorker_GagalKirimMenandaiFailed memverifikasi bahwa kegagalan
// pengiriman tidak meninggalkan status 'queued' menggantung, melainkan
// ditandai 'failed' supaya bisa di-retry lewat endpoint resend.
func TestEmailWorker_GagalKirimMenandaiFailed(t *testing.T) {
	_, repo := setupWorkerTestDB(t)
	sender := &service.FailNextSender{}

	cfg := &config.Config{EmailRateLimitPerSec: 1000}
	w := NewEmailWorker(cfg, repo, sender)
	w.Start(context.Background())
	defer w.Stop()

	voter := seedVoter(t, repo, "voter-fail-1", "9900000002", "gagal.satu@stu.pnj.ac.id", "pending")
	w.Enqueue(voter.ID)

	waitForNotifyStatus(t, repo, voter.ID, "failed")
	assert.Equal(t, 1, sender.CallsCount())

	// NotifiedAt harus tetap kosong karena email tidak pernah terkirim.
	updated, err := repo.FindByID(voter.ID)
	require.NoError(t, err)
	assert.Nil(t, updated.NotifiedAt)
}

// TestEmailWorker_MelewatiPemilihYangSudahTerkirim memastikan tidak ada
// email ganda ketika voter diantrekan ulang padahal statusnya sudah 'sent'.
func TestEmailWorker_MelewatiPemilihYangSudahTerkirim(t *testing.T) {
	_, repo := setupWorkerTestDB(t)
	sender := service.NewMockEmailSender()

	cfg := &config.Config{EmailRateLimitPerSec: 1000}
	w := NewEmailWorker(cfg, repo, sender)
	w.Start(context.Background())
	defer w.Stop()

	voter := seedVoter(t, repo, "voter-sent-2", "9900000003", "sudah.terkirim@stu.pnj.ac.id", "sent")
	w.Enqueue(voter.ID)

	// Beri waktu worker memproses antrean.
	time.Sleep(500 * time.Millisecond)

	assert.Equal(t, 0, sender.SentCount(), "email tidak boleh dikirim ulang untuk pemilih berstatus sent")
}

// TestEmailWorker_TriggerBatchMemprosesPending memastikan polling berkala /
// trigger batch mengambil pemilih yang masih pending dari database, bukan
// hanya dari antrean in-memory.
func TestEmailWorker_TriggerBatchMemprosesPending(t *testing.T) {
	_, repo := setupWorkerTestDB(t)
	sender := service.NewMockEmailSender()

	cfg := &config.Config{EmailRateLimitPerSec: 1000}
	w := NewEmailWorker(cfg, repo, sender)
	w.Start(context.Background())
	defer w.Stop()

	voter := seedVoter(t, repo, "voter-pending-1", "9900000004", "masih.pending@stu.pnj.ac.id", "pending")
	w.TriggerBatch()

	waitForNotifyStatus(t, repo, voter.ID, "sent")
	assert.Equal(t, 1, sender.SentCount())
}

// TestEmailWorker_StopMenghentikanGoroutine memastikan Stop() tidak menggantung
// dan worker berhenti dengan bersih (graceful shutdown).
func TestEmailWorker_StopMenghentikanGoroutine(t *testing.T) {
	_, repo := setupWorkerTestDB(t)
	sender := service.NewMockEmailSender()

	cfg := &config.Config{EmailRateLimitPerSec: 1000}
	w := NewEmailWorker(cfg, repo, sender)
	w.Start(context.Background())

	done := make(chan struct{})
	go func() {
		w.Stop()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker tidak berhenti dalam 5 detik")
	}
}

// TestEmailWorker_AntreanPenuhTidakBlocking memastikan Enqueue tidak pernah
// memblokir pemanggil meskipun antrean sudah penuh.
func TestEmailWorker_AntreanPenuhTidakBlocking(t *testing.T) {
	_, repo := setupWorkerTestDB(t)
	sender := service.NewMockEmailSender()

	// Worker sengaja TIDAK dijalankan: antrean akan menumpuk.
	cfg := &config.Config{EmailRateLimitPerSec: 1000}
	w := NewEmailWorker(cfg, repo, sender)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 6000; i++ {
			w.Enqueue("id-penuh")
		}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Enqueue memblokir saat antrean penuh")
	}
}

package worker

import (
	"context"
	"log"
	"sync"
	"time"

	"pemira-backend/internal/config"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"
	"pemira-backend/internal/service"
)

type EmailWorker interface {
	Start(ctx context.Context)
	Stop()
	Enqueue(voterID string)
	TriggerBatch()
}

type emailWorker struct {
	cfg         *config.Config
	voterRepo   repository.VoterRepository
	emailSender service.EmailSender
	queue       chan string
	triggerChan chan struct{}
	stopChan    chan struct{}
	wg          sync.WaitGroup
	rateDelay   time.Duration
}

func NewEmailWorker(cfg *config.Config, voterRepo repository.VoterRepository, emailSender service.EmailSender) EmailWorker {
	rateLimit := cfg.EmailRateLimitPerSec
	if rateLimit <= 0 {
		rateLimit = 5
	}
	delay := time.Second / time.Duration(rateLimit)

	return &emailWorker{
		cfg:         cfg,
		voterRepo:   voterRepo,
		emailSender: emailSender,
		queue:       make(chan string, 5000),
		triggerChan: make(chan struct{}, 10),
		stopChan:    make(chan struct{}),
		rateDelay:   delay,
	}
}

func (w *emailWorker) Start(ctx context.Context) {
	w.wg.Add(1)
	go w.run(ctx)
	log.Printf("[WORKER] Background Email Worker aktif (Rate delay: %v)", w.rateDelay)
}

func (w *emailWorker) Stop() {
	close(w.stopChan)
	w.wg.Wait()
	log.Printf("[WORKER] Background Email Worker berhenti cleanly")
}

func (w *emailWorker) Enqueue(voterID string) {
	select {
	case w.queue <- voterID:
	default:
		log.Printf("[WORKER] Antrean email penuh, voter ID %s akan diproses saat polling berkala", voterID)
	}
}

func (w *emailWorker) TriggerBatch() {
	select {
	case w.triggerChan <- struct{}{}:
	default:
	}
}

func (w *emailWorker) run(ctx context.Context) {
	defer w.wg.Done()

	// Polling berkala setiap 15 detik jika ada pending/failed voters di database
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stopChan:
			return
		case voterID := <-w.queue:
			w.processSingleVoter(voterID)
			time.Sleep(w.rateDelay)
		case <-w.triggerChan:
			w.processPendingBatch()
		case <-ticker.C:
			w.processPendingBatch()
		}
	}
}

func (w *emailWorker) processSingleVoter(voterID string) {
	voter, err := w.voterRepo.FindByID(voterID)
	if err != nil || voter == nil {
		return
	}

	// Hanya kirim jika belum terkirim
	if voter.NotifyStatus == "sent" {
		return
	}

	w.sendEmailAndUpdate(voter)
}

func (w *emailWorker) processPendingBatch() {
	voters, err := w.voterRepo.FindUnnotifiedVoters(50)
	if err != nil || len(voters) == 0 {
		return
	}

	log.Printf("[WORKER] Menemukan %d pemilih dengan status pending/failed, memproses pengiriman email...", len(voters))
	for _, v := range voters {
		select {
		case <-w.stopChan:
			return
		default:
		}

		currVoter := v
		w.sendEmailAndUpdate(&currVoter)
		time.Sleep(w.rateDelay)
	}
}

func (w *emailWorker) sendEmailAndUpdate(voter *domain.Voter) {
	_ = w.voterRepo.UpdateNotifyStatus(voter.ID, "queued", nil)

	err := w.emailSender.SendVoterNotification(voter.Email, voter.FullName, voter.NIM, voter.Faculty, voter.Major)
	if err != nil {
		log.Printf("[WORKER] Gagal mengirim email ke %s (%s): %v", voter.Email, voter.NIM, err)
		_ = w.voterRepo.UpdateNotifyStatus(voter.ID, "failed", nil)
		return
	}

	now := time.Now()
	_ = w.voterRepo.UpdateNotifyStatus(voter.ID, "sent", &now)
	log.Printf("[WORKER] Email notifikasi berhasil dikirim ke %s (%s)", voter.Email, voter.NIM)
}

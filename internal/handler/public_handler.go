package handler

import (
	"math"
	"net/http"
	"pemira-backend/internal/repository"
	"time"

	"github.com/gin-gonic/gin"
)

// PublicHandler menyajikan statistik agregat yang aman ditayangkan kepada publik
// tanpa autentikasi. Handler ini HANYA mengembalikan hitungan partisipasi
// (total DPT, jumlah yang sudah mencoblos, persentase kehadiran).
//
// PRIVASI: angka-angka tersebut bersifat agregat dan tidak dapat membuka pilihan
// siapa pun. Perolehan suara per paslon (tally) TIDAK PERNAH diekspos di sini —
// tetap berada di balik quorum ganda KPU + Bawaslu pada /admin/tally.
type PublicHandler struct {
	voterRepo repository.VoterRepository
}

func NewPublicHandler(voterRepo repository.VoterRepository) *PublicHandler {
	return &PublicHandler{voterRepo: voterRepo}
}

// GetPublicTurnout mengembalikan hitungan partisipasi real-time untuk papan utama:
// berapa pemilih yang sudah mencoblos, berapa total DPT, dan persentase kehadiran.
// Angkanya selalu senyaring terkini karena dihitung langsung dari basis data.
func (h *PublicHandler) GetPublicTurnout(c *gin.Context) {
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
		"percentage":  math.Round(percentage*100) / 100,
		"timestamp":   time.Now().Format(time.RFC3339),
	})
}

package handler

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"pemira-backend/internal/domain"
	"pemira-backend/internal/repository"
)

// seedVoters membuat n pemilih DPT; votedCount di antaranya sudah mencoblos.
func seedVoters(t *testing.T, db *gorm.DB, total int, votedCount int) {
	t.Helper()
	voters := make([]domain.Voter, 0, total)
	for i := 0; i < total; i++ {
		voters = append(voters, domain.Voter{
			ID:         uuid.New().String(),
			NIM:        fmt.Sprintf("2326%04d", i),
			FullName:   fmt.Sprintf("Mahasiswa Uji %d", i),
			Email:      fmt.Sprintf("uji-%d@stu.pnj.ac.id", i),
			Faculty:    "Teknik",
			Major:      "Teknik Informatika",
			Generation: 2023,
			HasVoted:   i < votedCount,
		})
	}
	if err := db.Create(&voters).Error; err != nil {
		t.Fatalf("gagal menyemai data pemilih uji: %v", err)
	}
}

func TestGetPublicTurnoutReturnsLiveVotedCountWithoutAuth(t *testing.T) {
	db, _, _, _ := setupTestAdminHandler(t)
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	// 10 pemilih DPT, 4 sudah mencoblos
	seedVoters(t, db, 10, 4)

	publicHandler := NewPublicHandler(repository.NewVoterRepository(db))

	r := gin.New()
	r.GET("/public/turnout", publicHandler.GetPublicTurnout)

	// TANPA header Authorization: endpoint ini harus bisa diakses publik
	req := httptest.NewRequest(http.MethodGet, "/public/turnout", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK untuk endpoint publik tanpa auth, got %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		TotalVoters int64   `json:"totalVoters"`
		VotedCount  int64   `json:"votedCount"`
		NotVoted    int64   `json:"notVoted"`
		Percentage  float64 `json:"percentage"`
		Timestamp   string  `json:"timestamp"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("gagal decode response turnout: %v", err)
	}

	if resp.TotalVoters != 10 {
		t.Errorf("expected totalVoters=10, got %d", resp.TotalVoters)
	}
	if resp.VotedCount != 4 {
		t.Errorf("expected votedCount=4 (yang sudah memilih), got %d", resp.VotedCount)
	}
	if resp.NotVoted != 6 {
		t.Errorf("expected notVoted=6, got %d", resp.NotVoted)
	}
	if math.Abs(resp.Percentage-40.0) > 0.01 {
		t.Errorf("expected percentage ~= 40.0, got %f", resp.Percentage)
	}
	if resp.Timestamp == "" {
		t.Error("expected timestamp terisi pada response turnout")
	}
}

func TestGetPublicTurnoutNeverLeaksVoteDistribution(t *testing.T) {
	db, _, _, _ := setupTestAdminHandler(t)
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	seedVoters(t, db, 5, 2)

	publicHandler := NewPublicHandler(repository.NewVoterRepository(db))

	r := gin.New()
	r.GET("/public/turnout", publicHandler.GetPublicTurnout)

	req := httptest.NewRequest(http.MethodGet, "/public/turnout", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
	}

	// Response publik hanya boleh memuat hitungan agregat partisipasi.
	// Data perolehan suara (tally/ballot) TIDAK BOLEH terekspos ke publik
	// — tetap dikunci di balik quorum KPU + Bawaslu.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("gagal decode response turnout: %v", err)
	}
	for _, forbidden := range []string{"tally", "ballots", "candidates", "votes"} {
		if _, exists := raw[forbidden]; exists {
			t.Errorf("response publik turnout membocorkan kunci terlarang %q", forbidden)
		}
	}
}

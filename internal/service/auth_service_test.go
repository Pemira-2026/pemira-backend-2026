package service

import (
	"context"
	"testing"

	"pemira-backend/internal/config"
	"pemira-backend/pkg/redis"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"time"
)

func TestStatelessOAuthStateReplayRejected(t *testing.T) {
	cfg := &config.Config{
		JWTSecret: "test-jwt-secret-for-stateless-oauth-state-32chars!",
	}
	svc := NewAuthService(nil, &redis.RedisService{Client: nil}, cfg)
	ctx := context.Background()

	state, err := svc.GenerateOAuthState(ctx)
	if err != nil {
		t.Fatalf("failed to generate state: %v", err)
	}

	valid, err := svc.ValidateOAuthState(ctx, state)
	if err != nil || !valid {
		t.Fatalf("first validation should succeed, got (%v, %v)", valid, err)
	}

	valid, err = svc.ValidateOAuthState(ctx, state)
	if valid || err == nil {
		t.Fatalf("replayed state must be rejected, got (%v, %v)", valid, err)
	}
}

func TestRegisterVoterIfNotExist_AddsCampusEmailToDPT(t *testing.T) {
	db, repo := setupTestDB(t)

	cfg := &config.Config{
		ServerEnv:                "test",
		CampusEmailDomain:        "stu.pnj.ac.id",
		VoterAutoRegister:        true,
		VoterAutoRegisterFaculty: "Teknik",
		VoterAutoRegisterMajor:   "Teknik Informatika dan Komputer",
	}
	svc := NewAuthService(repo, &redis.RedisService{Client: nil}, cfg)

	// Login pertama: email kampus langsung masuk DPT.
	voter, err := svc.RegisterVoterIfNotExist("13523001@stu.pnj.ac.id", "Andi Pratama")
	require.NoError(t, err)
	require.NotNil(t, voter)
	assert.Equal(t, "13523001@stu.pnj.ac.id", voter.Email)
	assert.Equal(t, "13523001", voter.NIM)
	assert.Equal(t, "Andi Pratama", voter.FullName)
	assert.Equal(t, "voter", voter.Role)
	assert.False(t, voter.HasVoted)
	assert.Equal(t, 2013, voter.Generation)

	// Login ulang email yang sama: idempoten, tidak membuat baris ganda.
	again, err := svc.RegisterVoterIfNotExist("13523001@stu.pnj.ac.id", "Andi Pratama")
	require.NoError(t, err)
	assert.Equal(t, voter.ID, again.ID)

	// Format email berbasis nama: NIM jadi slug, angkatan tahun berjalan.
	v2, err := svc.RegisterVoterIfNotExist("budi.santoso@stu.pnj.ac.id", "Budi Santoso")
	require.NoError(t, err)
	assert.Equal(t, "budi-santoso", v2.NIM)
	assert.Equal(t, time.Now().Year(), v2.Generation)

	// Hitungan turnout real-time mengikuti DPT yang tumbuh dari login nyata.
	total, voted, err := repo.GetTurnoutStats()
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	assert.Equal(t, int64(0), voted)

	// Setelah semua pemilih mencoblos, voted ikut naik.
	ok, err := repo.AtomicMarkVoted(db, voter.ID, "receipt-hash-1")
	require.NoError(t, err)
	assert.True(t, ok)

	total, voted, err = repo.GetTurnoutStats()
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	assert.Equal(t, int64(1), voted)
}

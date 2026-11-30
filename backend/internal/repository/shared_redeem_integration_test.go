//go:build integration

package repository

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

// failRedeemGrant injects a failure after the claim but before commit.
type failRedeemGrant struct{ service.UserRepository }

func (failRedeemGrant) UpdateBalance(context.Context, int64, float64) error {
	return errors.New("injected balance failure")
}

func TestSharedRedeem(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	codes := NewRedeemCodeRepository(client)
	users := NewUserRepository(client, integrationDB)
	svc := service.NewRedeemService(codes, users, nil, nil, nil, client, nil, nil)
	newUser := func(t *testing.T, suffix string) int64 {
		u, err := client.User.Create().SetEmail("shared-" + suffix + "@example.test").SetPasswordHash("test").SetBalance(0).Save(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, client.User.DeleteOneID(u.ID).Exec(ctx)) })
		return u.ID
	}
	newCode := func(t *testing.T, name string) *service.RedeemCode {
		c := &service.RedeemCode{Code: name, MaxUses: 2, Type: service.RedeemTypeBalance, Value: 5, Status: service.StatusUnused}
		require.NoError(t, codes.Create(ctx, c))
		t.Cleanup(func() { require.NoError(t, client.RedeemCode.DeleteOneID(c.ID).Exec(ctx)) })
		return c
	}
	race := func(code string, ids ...int64) []error {
		start := make(chan struct{})
		results := make(chan error, len(ids))
		for _, id := range ids {
			go func() { <-start; _, err := svc.Redeem(ctx, id, code); results <- err }()
		}
		close(start)
		errs := make([]error, 0, len(ids))
		for range ids {
			errs = append(errs, <-results)
		}
		return errs
	}
	t.Run("claim once per user and serialize the last slot", func(t *testing.T) {
		first := newUser(t, "first")
		second := newUser(t, "second")
		third := newUser(t, "third")
		c := newCode(t, "SHARED-LAST")
		checkRace := func(errs []error, expected error) {
			success, rejected := 0, 0
			for _, err := range errs {
				if err == nil {
					success++
				} else {
					require.ErrorIs(t, err, expected)
					rejected++
				}
			}
			require.Equal(t, 1, success)
			require.Equal(t, 1, rejected)
		}
		checkRace(race(c.Code, first, first), service.ErrRedeemCodeAlreadyClaimed)
		partial, err := codes.GetByID(ctx, c.ID)
		require.NoError(t, err)
		require.Equal(t, service.StatusUnused, partial.Status)
		require.Equal(t, 1, partial.UsedCount)
		require.ErrorIs(t, codes.Delete(ctx, c.ID), service.ErrRedeemCodeUsed)
		disabled := service.StatusDisabled
		_, err = codes.BatchUpdate(ctx, []int64{c.ID}, service.RedeemCodeBatchUpdateFields{Status: &disabled})
		require.NoError(t, err)
		_, err = svc.Redeem(ctx, second, c.Code)
		require.ErrorIs(t, err, service.ErrRedeemCodeDisabled)
		active := service.StatusUnused
		_, err = codes.BatchUpdate(ctx, []int64{c.ID}, service.RedeemCodeBatchUpdateFields{Status: &active})
		require.NoError(t, err)
		checkRace(race(c.Code, second, third), service.ErrRedeemCodeExhausted)
		full, err := codes.GetByID(ctx, c.ID)
		require.NoError(t, err)
		require.Equal(t, service.StatusUsed, full.Status)
		require.Equal(t, 2, full.UsedCount)
		claims, total, err := svc.ListClaims(ctx, c.ID, pagination.PaginationParams{Page: 1, PageSize: 10})
		require.NoError(t, err)
		require.EqualValues(t, 2, total)
		require.Len(t, claims, 2)
		for _, claim := range claims {
			require.NotEmpty(t, claim.Email)
			history, err := codes.ListByUser(ctx, claim.UserID, 10)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.Equal(t, claim.UserID, *history[0].UsedBy)
			require.True(t, claim.UsedAt.Equal(*history[0].UsedAt))
			u, err := users.GetByID(ctx, claim.UserID)
			require.NoError(t, err)
			require.Equal(t, 5.0, u.Balance)
			sum, err := codes.SumPositiveBalanceByUser(ctx, claim.UserID)
			require.NoError(t, err)
			require.Equal(t, 5.0, sum)
		}
	})
	t.Run("grant failure rolls back and permits retry", func(t *testing.T) {
		id := newUser(t, "retry")
		c := newCode(t, "SHARED-RETRY")
		failing := service.NewRedeemService(codes, failRedeemGrant{users}, nil, nil, nil, client, nil, nil)
		_, err := failing.Redeem(ctx, id, c.Code)
		require.ErrorContains(t, err, "injected balance failure")
		after, err := codes.GetByID(ctx, c.ID)
		require.NoError(t, err)
		require.Zero(t, after.UsedCount)
		claims, _, err := svc.ListClaims(ctx, c.ID, pagination.PaginationParams{Page: 1, PageSize: 10})
		require.NoError(t, err)
		require.Empty(t, claims)
		_, err = svc.Redeem(ctx, id, c.Code)
		require.NoError(t, err)
	})
	t.Run("expiry rechecked after waiting for row lock", func(t *testing.T) {
		id := newUser(t, "expiry")
		c := newCode(t, "SHARED-EXPIRY")
		tx, err := integrationDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer tx.Rollback()
		// The initial lookup sees an unexpired code; only the locked read sees the new deadline.
		_, err = tx.ExecContext(ctx, `UPDATE redeem_codes SET expires_at=clock_timestamp() WHERE id=$1`, c.ID)
		require.NoError(t, err)
		result := make(chan error, 1)
		go func() { _, err := svc.Redeem(ctx, id, c.Code); result <- err }()
		require.Eventually(t, func() bool {
			var n int
			err := integrationDB.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query ILIKE '%redeem_codes%FOR UPDATE%'`).Scan(&n)
			return err == nil && n > 0
		}, 5*time.Second, 20*time.Millisecond)
		require.NoError(t, tx.Commit())
		require.ErrorIs(t, <-result, service.ErrRedeemCodeExpired)
		after, err := codes.GetByID(ctx, c.ID)
		require.NoError(t, err)
		require.Zero(t, after.UsedCount)
	})
}

// Exercise the actual upgrade SQL with rows that predate the claims table.
func TestSharedRedeemMigrationBackfill(t *testing.T) {
	tx := testTx(t)
	_, err := tx.Exec(`CREATE SCHEMA redeem_upgrade_test; SET LOCAL search_path = redeem_upgrade_test;
 CREATE TABLE users (id bigint PRIMARY KEY); INSERT INTO users VALUES (42);
 CREATE TABLE redeem_codes (id bigint PRIMARY KEY, type text, value numeric, validity_days int, used_by bigint, used_at timestamptz, created_at timestamptz, status text);
 INSERT INTO redeem_codes VALUES (1,'balance',5,0,42,NULL,now(),'used'), (2,'admin_balance',3,0,42,now(),now(),'used'), (3,'invitation',0,0,NULL,now(),now(),'used'), (4,'subscription',0,30,NULL,NULL,now(),'unused');`)
	require.NoError(t, err)
	migration, err := migrations.FS.ReadFile("253_shared_redeem_codes.sql")
	require.NoError(t, err)
	_, err = tx.Exec(string(migration))
	require.NoError(t, err)
	var defaultLimit, used, claims int
	var credited float64
	require.NoError(t, tx.QueryRow(`SELECT count(*) FILTER (WHERE max_uses=1), sum(used_count) FROM redeem_codes`).Scan(&defaultLimit, &used))
	require.Equal(t, 4, defaultLimit)
	require.Equal(t, 3, used)
	require.NoError(t, tx.QueryRow(`SELECT count(*),sum(value)::float8 FROM redeem_code_usages WHERE user_id=42`).Scan(&claims, &credited))
	require.Equal(t, 2, claims)
	require.Equal(t, 8.0, credited)
}

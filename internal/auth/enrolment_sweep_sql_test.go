package auth_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/crypto"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestSecondFactorSurvivesADatabaseFailureAtEveryStep fails each statement
// of a TOTP factor's life in turn (testdb.QueryFailer.Sweep): it is begun
// and confirmed for a pending session, checked, verified with a code and
// with a recovery code, its recovery codes renewed and counted, and the
// factor disabled. Each run is a fresh account.
// A failed statement fails its call with the cause; a failed confirmation
// leaves the account without a confirmed factor.
func TestSecondFactorSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	raw := gen.New(d.Pool())
	var key [32]byte
	copy(key[:], "enrolment-test-key-0000000000001")
	clock := newMutableClock(time.Now().Truncate(30 * time.Second))
	tp := auth.NewTOTP(auth.NewSQLTOTPStore(d), crypto.NewBox(key), "Pulsix", clock.Now)
	e := auth.NewEnrolment(tp, nil, auth.NewSessions(gen.New(d), time.Now), d)
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		uid := seedReaperUser(t, raw, "sweep-"+strconv.Itoa(n)+"@example.test")
		session := createSessionAt(t, raw, uid, time.Now().Add(time.Hour), false)
		return func() error {
			clock.Advance(time.Minute)
			secret, _, err := tp.BeginEnrol(ctx, uid, "user@example.test", "")
			if err != nil {
				return err
			}
			codes, _, _, err := e.ConfirmTOTP(ctx, uid, session, codeAt(t, secret, clock))
			if err != nil {
				return err
			}
			if _, err := tp.Enabled(ctx, uid); err != nil {
				return err
			}
			clock.Advance(time.Minute)
			if _, err := tp.Verify(ctx, uid, codeAt(t, secret, clock)); err != nil {
				return err
			}
			if _, err := tp.VerifyRecovery(ctx, uid, codes[0]); err != nil {
				return err
			}
			if _, err := tp.RegenerateRecoveryCodes(ctx, uid); err != nil {
				return err
			}
			if _, err := tp.RecoveryCodesRemaining(ctx, uid); err != nil {
				return err
			}
			return tp.Disable(ctx, uid)
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 20 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}

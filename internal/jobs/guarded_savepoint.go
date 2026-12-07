package jobs

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
)

// inFailedSQLTransaction is Postgres' SQLSTATE for a statement sent to a
// transaction an earlier failed statement aborted.
const inFailedSQLTransaction = "25P02"

// errSavepointLost is guardedSavepoint's unrecoverable failure: the
// transaction the port ran in is gone or unusable past its guard.
var errSavepointLost = errors.New("the terminal transition's transaction was lost in a port")

// guardedSavepoint runs call, a port the terminal transition hands its
// transaction to through ctx, under the savepoint name, so that the port
// failing — an error, a panic turned into one, a statement that aborts the
// transaction — undoes only its own writes and the transition still
// commits (final review M5, fix round 1 Important #2).
//
// The port's savepoint sits inside a guard, name_guard, and the step ends
// on the guard (backlog 2.156): RELEASE and ROLLBACK TO act on the named
// savepoint and those opened after it, never on an earlier one, so a port
// that releases or rolls back its own savepoint cannot take the recovery
// point away. A success releases the guard and keeps the port's writes; a
// failure, or a success over a transaction the port left aborted (the
// release fails), rolls back to the guard. It returns nil only when the
// port's writes are kept.
//
// A port that releases the guard by name, or ends the transaction with
// COMMIT or ROLLBACK, leaves no guard to roll back to: the error then
// wraps errSavepointLost, and the caller must return it, so the
// transition fails as a whole. Carrying on would run the transition's
// remaining statements outside its transaction — each autocommitting on
// its own, without the organization binding — and report a success that
// a ROLLBACK had undone. After a COMMIT the job is terminal and a retry is
// a no-op, so the steps after the port never run for it — the rest of the
// transition, streams.removeAll, cancels.remove and applySources — except
// the payload wipe, which terminate still runs (wipeAfterLostTransaction).
//
// name is a constant of the caller's, never input; port names the callee
// in the errors.
func (q *SQLQueue) guardedSavepoint(ctx context.Context, name, port string, call func() error) error {
	guard := name + "_guard"
	// One argument-less Exec is one simple-protocol round trip for both.
	if _, err := q.db.Exec(ctx, `SAVEPOINT `+guard+`; SAVEPOINT `+name); err != nil {
		return fmt.Errorf("open savepoint %s: %w", name, err)
	}
	err := call()
	if err == nil {
		_, relErr := q.db.Exec(ctx, `RELEASE SAVEPOINT `+guard)
		if relErr == nil {
			return nil
		}
		err = fmt.Errorf("release savepoint %s: %w", guard, relErr)
		var pgErr *pgconn.PgError
		if errors.As(relErr, &pgErr) && pgErr.Code == inFailedSQLTransaction {
			err = fmt.Errorf("%s answered success over a swallowed failed statement (release savepoint %s): %w", port, guard, relErr)
		}
	}
	if _, rbErr := q.db.Exec(ctx, `ROLLBACK TO SAVEPOINT `+guard+`; RELEASE SAVEPOINT `+guard); rbErr != nil {
		return fmt.Errorf("%w: roll back to savepoint %s: %w", errSavepointLost, guard, errors.Join(err, rbErr))
	}
	return err
}

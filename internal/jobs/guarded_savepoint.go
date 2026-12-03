package jobs

import (
	"context"
	"errors"
	"fmt"
)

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
// port's writes are kept. Only a port that names the guard or ends the
// transaction is beyond recovery; the transition then fails as a whole.
//
// name is a constant of the caller's, never input.
func (q *SQLQueue) guardedSavepoint(ctx context.Context, name string, call func() error) error {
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
	}
	if _, rbErr := q.db.Exec(ctx, `ROLLBACK TO SAVEPOINT `+guard+`; RELEASE SAVEPOINT `+guard); rbErr != nil {
		return errors.Join(err, fmt.Errorf("roll back to savepoint %s: %w", guard, rbErr))
	}
	return err
}

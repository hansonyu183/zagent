package sandbox

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// UpdateStopped reserves the existing schedule and stage name. Only the
// installer can address the stopped target through commit and readback.
func (f FreehandInstaller) UpdateStopped(ctx context.Context, tx pgx.Tx, agent, id string, resume bool, install func(context.Context, string) error, confirm func(context.Context, pgx.Tx) error) error {
	// A committed update leaves active=true even if its private boot later exited.
	tag, err := tx.Exec(ctx, "SELECT 1 FROM sandbox_schedule WHERE agent=$1 AND ($2 OR NOT active) FOR UPDATE", agent, resume)
	if err != nil || tag.RowsAffected() != 1 || checkScheduleHold(ctx, tx, agent) != 200 {
		return errors.New("requires eligible, unheld schedule")
	}
	m := newManager(f.Socket, f.Image)
	defer m.client.CloseIdleConnections()
	c, code := m.inspect(ctx, agent)
	stage := context.WithValue(ctx, stagedContainer{}, stagedContainer{agent, "za-stage-" + agent})
	if resume {
		if code != 404 {
			return errors.New("public target must be absent")
		}
		c, code = m.inspect(stage, agent)
	}
	if code != 200 || c.ID != id || c.Image != f.Image || c.State.Status != "exited" {
		return errors.New("requires stopped installed container")
	}
	// Never use publish's destructive create-conflict cleanup for an existing sandbox.
	rename := func(ctx context.Context, prefix string) error {
		if m.engine(ctx, "POST", "containers/"+id+"/rename?name="+prefix+agent, nil, nil) != 200 {
			return errors.New("rename unconfirmed; inspect sandbox")
		}
		return nil
	}
	if !resume {
		if err := rename(ctx, "za-stage-"); err != nil {
			return err
		}
	}
	private := context.WithValue(ctx, stagedContainer{}, stagedContainer{agent, id})
	if code, err := m.changeScheduled(private, tx, agent, c, "start"); err != nil || code != 204 {
		return errors.New("start unconfirmed; inspect staged sandbox")
	}
	started := StartedAt(private, f.Socket, agent, id)
	if started.IsZero() {
		return errors.New("cannot verify staged start")
	}
	if err := install(private, id); err != nil {
		// Only stop the boot we started. Restore discovery while still holding
		// the schedule lock, and only after proving it has exited.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(private), 30*time.Second)
		defer cancel()
		if StartedAt(cleanup, f.Socket, agent, id) != started || m.change(cleanup, agent, c, "stop", resources{}) != 204 {
			return errors.New("stop unconfirmed; inspect staged sandbox")
		}
		stopped, code := m.inspect(cleanup, agent)
		if code != 200 || stopped.State.Status != "exited" {
			return errors.New("staged sandbox exit unconfirmed")
		}
		if resume {
			return err
		}
		return errors.Join(err, rename(cleanup, "zagent-"))
	}
	if tx.Commit(private) != nil {
		return errors.New("commit unconfirmed; inspect staged sandbox")
	}
	// Keep governance and schedule locked from independent readback through
	// publication. Require the original private name, ID and loaded boot.
	return pgx.BeginFunc(stage, tx.Conn(), func(read pgx.Tx) error {
		if err := confirm(stage, read); err != nil {
			return err
		}
		if _, code := lockExistingSchedule(stage, read, agent, true); code != 200 ||
			!StartedAt(stage, f.Socket, agent, id).Equal(started) {
			return errors.New("staged installation changed; inspect sandbox")
		}
		return rename(ctx, "zagent-")
	})
}

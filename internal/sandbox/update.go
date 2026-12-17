package sandbox

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// UpdateStopped reserves the existing schedule and stage name. Only the
// installer can address the stopped target through commit and readback.
func (f FreehandInstaller) UpdateStopped(ctx context.Context, tx pgx.Tx, agent, id string, install func(context.Context, string) error, confirm func(context.Context) error) error {
	// Unlike first use, never create a missing schedule.
	tag, err := tx.Exec(ctx, "SELECT 1 FROM sandbox_schedule WHERE agent=$1 AND NOT active FOR UPDATE", agent)
	if err != nil || tag.RowsAffected() != 1 || checkScheduleHold(ctx, tx, agent) != 200 {
		return errors.New("requires inactive, unheld schedule")
	}
	m := newManager(f.Socket, f.Image)
	defer m.client.CloseIdleConnections()
	c, code := m.inspect(ctx, agent)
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
	if err := rename(ctx, "za-stage-"); err != nil {
		return err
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
		return errors.Join(err, rename(cleanup, "zagent-"))
	}
	if tx.Commit(private) != nil {
		return errors.New("commit unconfirmed; inspect staged sandbox")
	}
	if err := confirm(private); err != nil {
		return err
	}
	return rename(ctx, "zagent-")
}

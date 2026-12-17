package sandbox

import (
	"context"
	"errors"
	"time"
)

// Only the trusted install callback resolves the unpublished container.
type stagedContainer struct{ agent, id string }

// FirstInstall never adopts an existing container. The callback must commit
// installation before returning success. Only then can ordinary clients find it.
func (f FreehandInstaller) FirstInstall(ctx context.Context, agent string, cpus, memoryMiB, diskMiB int64, commit func(context.Context, string) error) error {
	if !ValidAgentID(agent) || !validLimits(cpus, memoryMiB) || diskMiB < 16 {
		return errors.New("invalid sandbox limits")
	}
	m := newManager(f.Socket, f.Image)
	defer m.client.CloseIdleConnections()
	var created creation
	limits := resources{cpus * 1e9, memoryMiB << 20, memoryMiB << 20, diskMiB}
	if m.createContainer(ctx, agent, limits, &created) != 200 || created.ID == "" {
		return errors.New("cannot reserve new sandbox")
	}
	id := created.ID
	defer func() {
		if id != "" {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			m.engine(cleanup, "DELETE", "containers/"+id+"?force=1&v=1", nil, nil)
		}
	}()
	if _, code := m.inspect(ctx, agent); code != 404 {
		return errors.New("target already exists or unavailable")
	}
	private := context.WithValue(ctx, stagedContainer{}, stagedContainer{agent, id})
	c, code := m.inspect(private, agent)
	if code != 200 || c.Image != f.Image || imageFramework(c.Config.Labels) != f.framework() || c.Config.User != "agent" {
		return errors.New("untrusted installation image")
	}
	if m.change(ctx, agent, c, "start", resources{}) != 204 {
		return errors.New("sandbox start failed")
	}
	if f.docker(ctx, "exec", id, "python", "-I", "-c", `import os,sys; sys.exit(bool(set(os.listdir("/workspace"))-{"lost+found"}))`).Run() != nil {
		return errors.New("requires a new empty workspace")
	}
	if err := commit(private, id); err != nil {
		return err
	}
	id = "" // A lost rename response may mean the sandbox is already live.
	if m.publish(ctx, agent, created.ID) != 200 {
		return errors.New("publication unconfirmed; inspect sandbox before retry")
	}
	return nil
}

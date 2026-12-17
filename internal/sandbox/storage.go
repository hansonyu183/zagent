package sandbox

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

const diskLabel = "com.zagent.diskMiB"

func (m *manager) create(ctx context.Context, id string, limits resources) int {
	labels := map[string]string{owner: id}
	host := struct {
		resources
		NetworkMode                 string
		CapDrop, SecurityOpt, Binds []string
		Init, ReadonlyRootfs        bool
		PidsLimit                   int
		Tmpfs                       map[string]string
	}{resources: limits, NetworkMode: "none", CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"}, Init: true, PidsLimit: 256}
	if limits.DiskMiB != 0 {
		volume := "za-data-" + id
		var v struct {
			Driver          string
			Options, Labels map[string]string
		}
		if code := m.engine(ctx, "GET", "volumes/"+volume, nil, decode(&v)); code != 200 {
			return code
		}
		size := strconv.FormatInt(limits.DiskMiB, 10)
		if v.Driver != "local" || v.Labels[owner] != id || v.Labels[diskLabel] != size || v.Options["type"] != "ext4" || !strings.HasPrefix(v.Options["device"], "/dev/disk/by-uuid/") || v.Options["o"] != "nodev,nosuid" {
			return 409
		}
		labels[diskLabel] = size
		host.ReadonlyRootfs = true
		host.Tmpfs = map[string]string{"/tmp": "size=64m,nodev,nosuid,noexec"}
		host.Binds = []string{volume + ":/workspace"}
	}
	return m.engine(ctx, "POST", "containers/create?name=zagent-"+id, map[string]any{
		"Image": m.image, "WorkingDir": "/workspace", "Labels": labels,
		"Volumes": map[string]struct{}{"/workspace": {}}, "HostConfig": host,
	}, nil)
}

// Keep the previous container until its replacement owns the same workspace.
// Only a stopped sandbox may be rebuilt, so the two never write concurrently.
func (m *manager) rebuild(ctx context.Context, id string, c container) int {
	if c.State.Status != "exited" && c.State.Status != "created" {
		return 409
	}
	if len(c.Mounts) != 1 || c.Mounts[0].Type != "volume" || c.Mounts[0].Destination != "/workspace" {
		return 409
	}
	if c.HostConfig.DiskMiB == 0 || c.Mounts[0].Name != "za-data-"+id {
		return 409
	}
	old := "containers/" + c.ID
	if code := m.engine(ctx, "POST", old+"/rename?name=za-backup-"+c.ID, nil, nil); code != 200 {
		return code
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	if code := m.create(finish, id, c.HostConfig.resources); code != 200 {
		if m.engine(finish, "POST", old+"/rename?name=zagent-"+id, nil, nil) != 200 {
			return 502
		}
		return code
	}
	next, code := m.inspect(finish, id)
	if code != 200 || len(next.Mounts) != 1 || next.Mounts[0] != c.Mounts[0] {
		return 502
	}
	if m.engine(finish, "DELETE", old, nil, nil) != 200 {
		return 502
	}
	return 204
}

type Environment struct {
	ID, Image                       string
	NanoCPUs, Memory, DiskMiB       int64
	ReadonlyRootfs, Running, Paused bool
}

// EnvironmentOf returns only portable settings, never raw labels, arguments or credentials.
func EnvironmentOf(ctx context.Context, socket, id string) (Environment, int) {
	m := newManager(socket, "")
	defer m.client.CloseIdleConnections()
	c, code := m.inspect(ctx, id)
	return Environment{c.ID, c.Image, c.HostConfig.NanoCPUs, c.HostConfig.Memory, c.HostConfig.DiskMiB, c.HostConfig.ReadonlyRootfs, c.State.Running, c.State.Paused}, code
}

// Recreate uses current host image and sandbox restrictions, never a saved
// Docker HostConfig, command, network, label set or mount supplied by a backup.
func Recreate(ctx context.Context, socket, image, id string, e Environment) (string, error) {
	if !ValidAgentID(id) || e.NanoCPUs < 1e9 || e.Memory < 16<<20 || e.DiskMiB != 0 && e.DiskMiB < 16 {
		return "", errors.New("invalid environment")
	}
	m := newManager(socket, image)
	defer m.client.CloseIdleConnections()
	if m.create(ctx, id, resources{e.NanoCPUs, e.Memory, e.Memory, e.DiskMiB}) != 200 {
		return "", errors.New("create failed")
	}
	c, code := m.inspect(ctx, id)
	if code != 200 || c.State.Status != "created" {
		return "", errors.New("container unavailable")
	}
	return c.ID, nil
}

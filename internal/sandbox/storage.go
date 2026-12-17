package sandbox

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

const configDir = "/run/zagent"
const freehandLabel = "com.zagent.freehand"
const rpcLabel = "com.zagent.rpc"

func imageFramework(labels map[string]string) string {
	if labels[freehandLabel] == "1" {
		return "freehand"
	}
	switch labels[rpcLabel] {
	case "codex", "pi":
		return labels[rpcLabel]
	}
	return ""
}

const diskLabel = "com.zagent.diskMiB"

type creation struct{ ID string }

func (m *manager) create(ctx context.Context, id string, limits resources) int {
	var created creation
	code := m.createContainer(ctx, id, limits, &created)
	if code != 200 {
		return code
	}
	return m.publish(ctx, id, created.ID)
}

// All creators reserve the same private name until the workspace can
// be exposed. Ordinary creation publishes immediately, while first install
// retains the reservation through the governance commit.
func (m *manager) createContainer(ctx context.Context, id string, limits resources, created *creation) int {
	name := "za-stage-" + id
	labels := map[string]string{owner: id}
	host := struct {
		resources
		NetworkMode                 string
		CapDrop, SecurityOpt, Binds []string
		Init, ReadonlyRootfs        bool
		PidsLimit                   int
		Tmpfs                       map[string]string
		Mounts                      []map[string]any `json:",omitempty"`
	}{resources: limits, NetworkMode: "none", CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"}, Init: true, PidsLimit: 256}
	image := m.image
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
		var trusted struct {
			ID     string
			Config struct{ Labels map[string]string }
		}
		if code := m.engine(ctx, "GET", "images/"+image+"/json", nil, decode(&trusted)); code != 200 {
			return code
		}
		image = trusted.ID
		if imageFramework(trusted.Config.Labels) != "" {
			host.Mounts = []map[string]any{{"Type": "volume", "Target": configDir, "ReadOnly": true, "VolumeOptions": map[string]any{"NoCopy": true, "Labels": map[string]string{owner: id}}}}
		}
		labels[diskLabel] = size
		host.ReadonlyRootfs = true
		host.Tmpfs = map[string]string{"/tmp": "size=64m,nodev,nosuid,noexec"}
		host.Binds = []string{volume + ":/workspace"}
	}
	return m.engine(ctx, "POST", "containers/create?name="+name, map[string]any{
		"Image": image, "WorkingDir": "/workspace", "Labels": labels,
		"Volumes": map[string]struct{}{"/workspace": {}}, "HostConfig": host,
	}, decode(created))
}

func (m *manager) publish(ctx context.Context, agent, id string) int {
	code := m.engine(ctx, "POST", "containers/"+id+"/rename?name=zagent-"+agent, nil, nil)
	if code == 409 {
		// A conflicting name was not published. Never remove by name or
		// on an ambiguous transport error.
		m.engine(ctx, "DELETE", "containers/"+id+"?force=1&v=1", nil, nil)
	}
	return code
}

// A quota sandbox has exactly one persistent workspace. Only the
// managed runtime image gets an additional, disposable, read-only volume.
func (c container) volumes(id string) (string, bool) {
	var workspace bool
	var config string
	for _, v := range c.Mounts {
		if v.Type != "volume" {
			return "", false
		}
		switch v.Destination {
		case "/workspace":
			workspace = v.RW && v.Name == "za-data-"+id
		case configDir:
			if v.RW || v.Name == "" || v.Name == "za-data-"+id {
				return "", false
			}
			config = v.Name
		default:
			return "", false
		}
	}
	return config, workspace && c.HostConfig.DiskMiB != 0 && (config != "") == (imageFramework(c.Config.Labels) != "")
}

// Keep the previous container until its replacement owns the same workspace.
// Only a stopped sandbox may be rebuilt, so the two never write concurrently.
func (m *manager) rebuild(ctx context.Context, id string, c container) int {
	if c.State.Status != "exited" && c.State.Status != "created" {
		return 409
	}
	prev, ok := c.volumes(id)
	if !ok {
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
	current, ok := next.volumes(id)
	if code != 200 || !ok || current != "" && current == prev {
		return 502
	}
	if m.engine(finish, "DELETE", old+"?v=1", nil, nil) != 200 {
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

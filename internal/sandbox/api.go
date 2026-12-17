// Package sandbox exposes the host management routes for a dedicated Docker engine.
package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const owner = "com.zagent.agent"

var agentID = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,62}$")

func ValidAgentID(id string) bool { return agentID.MatchString(id) }

type manager struct {
	client http.Client
	image  string
	db     *pgxpool.Pool
}

func newManager(socket, image string) *manager {
	return &manager{image: image, client: http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

// OwnedID resolves a managed sandbox without using its mutable name for execution.
func OwnedID(ctx context.Context, socket, agent string) (string, int) {
	id, _, code := OwnedRuntime(ctx, socket, agent)
	return id, code
}

// OwnedRuntime selects the client admission path from the managed image.
func OwnedRuntime(ctx context.Context, socket, agent string) (string, string, int) {
	c, code := owned(ctx, socket, agent)
	return c.ID, imageFramework(c.Config.Labels), code
}

// StartedAt identifies the running generation of an already attached container.
// A missing or changed owner, ID or invalid timestamp is not lifecycle evidence.
func StartedAt(ctx context.Context, socket, agent, id string) time.Time {
	c, code := owned(ctx, socket, agent)
	if code != 200 || c.ID != id {
		return time.Time{}
	}
	return runningSince(c)
}

func runningSince(c container) time.Time {
	if c.State.Status != "running" {
		return time.Time{}
	}
	started, _ := time.Parse(time.RFC3339Nano, c.State.StartedAt)
	return started
}

func owned(ctx context.Context, socket, agent string) (container, int) {
	m := newManager(socket, "")
	defer m.client.CloseIdleConnections()
	return m.inspect(ctx, agent)
}

func (m *manager) inspect(ctx context.Context, id string) (container, int) {
	var c container
	if !ValidAgentID(id) {
		return c, 400
	}
	ref := "zagent-" + id
	if staged, ok := ctx.Value(stagedContainer{}).(stagedContainer); ok && staged.agent == id {
		ref = staged.id
	}
	code := m.engine(ctx, "GET", "containers/"+ref+"/json", nil, decode(&c))
	if code == 200 && c.Config.Labels[owner] != id {
		return container{}, 409
	}
	c.HostConfig.DiskMiB, _ = strconv.ParseInt(c.Config.Labels[diskLabel], 10, 64)
	return c, code
}

func New(socket, image string, isAdmin func(*http.Request) bool) http.Handler {
	return newManager(socket, image).routes(isAdmin)
}

func (m *manager) routes(isAdmin func(*http.Request) bool) http.Handler {
	mux := http.NewServeMux()
	const base = "/sandboxes/{agent}"
	mux.HandleFunc("GET "+base, m.operation("status"))
	mux.HandleFunc("POST "+base, m.operation("create"))
	mux.HandleFunc("PUT "+base, m.operation("update"))
	mux.HandleFunc("GET "+base+"/logs", m.operation("logs"))
	mux.HandleFunc("POST "+base+"/clone/{target}", m.operation("clone"))
	if m.db != nil {
		mux.HandleFunc("POST "+base+"/wake", m.operation("wake"))
		mux.HandleFunc("GET "+base+"/policy", m.operation("policy"))
		mux.HandleFunc("PUT "+base+"/policy", m.operation("policy"))
	}
	for _, action := range []string{"start", "stop", "restart", "rebuild"} {
		mux.HandleFunc("POST "+base+"/"+action, m.operation(action))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !isAdmin(r) {
			w.WriteHeader(403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type mount struct {
	Name, Destination, Type string
	RW                      bool
}

type container struct {
	ID, Image  string
	Mounts     []mount
	HostConfig struct {
		resources
		ReadonlyRootfs bool
		NetworkMode    string
	}
	Config struct {
		Labels map[string]string
		User   string
	}
	State struct {
		Status                string
		Running, Paused       bool
		ExitCode              int
		OOMKilled             bool
		Error                 string
		StartedAt, FinishedAt string
	}
}

type resources struct {
	NanoCPUs   int64
	Memory     int64
	MemorySwap int64
	DiskMiB    int64 `json:"-"`
}

func (m *manager) operation(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("agent")
		if action == "create" && !ValidAgentID(id) {
			w.WriteHeader(400)
			return
		}
		ctx := r.Context()
		var limits resources
		if action == "create" || action == "update" {
			var ok bool
			limits, ok = configuration(w, r)
			if !ok {
				return
			}
			if action == "create" {
				m.createResponse(w, ctx, id, limits)
				return
			}
			if limits.DiskMiB != 0 {
				w.WriteHeader(400)
				return
			}
		}
		if m.db != nil && (action == "start" || action == "stop" || action == "restart" || action == "wake" || action == "policy" || action == "rebuild") {
			m.scheduled(w, r, id, action)
			return
		}
		c, code := m.inspect(ctx, id)
		if code != 200 {
			w.WriteHeader(code)
			return
		}

		switch action {
		case "clone":
			target := r.PathValue("target")
			if !ValidAgentID(target) || target == id {
				w.WriteHeader(400)
				return
			}
			m.createResponse(w, ctx, target, c.HostConfig.resources)
			return
		case "logs":
			m.logs(w, ctx, c)
			return
		case "status":
			m.status(w, ctx, c)
			return
		}
		w.WriteHeader(m.change(ctx, id, c, action, limits))
	}
}

func (m *manager) createResponse(w http.ResponseWriter, ctx context.Context, id string, limits resources) {
	code := m.create(ctx, id, limits)
	if code == 200 {
		code = 201
	}
	w.WriteHeader(code)
}

func (m *manager) change(ctx context.Context, id string, c container, action string, limits resources) int {
	var body any
	switch action {
	case "rebuild":
		return m.rebuild(ctx, id, c)
	case "wake":
		if c.State.Status == "running" {
			return 204
		}
		action = "start"
	case "update":
		body = limits
	}
	code := m.engine(ctx, "POST", "containers/"+c.ID+"/"+action, body, nil)
	if code == 200 {
		code = 204
	}
	return code
}

func validLimits(cpus, memoryMiB int64) bool {
	return cpus >= 1 && cpus <= 128 && memoryMiB >= 16 && memoryMiB <= 1048576
}

func configuration(w http.ResponseWriter, r *http.Request) (resources, bool) {
	var config map[string]int64
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	err := dec.Decode(&config)
	cpus, memory := config["cpus"], config["memoryMiB"]
	disk, present := config["diskMiB"]
	delete(config, "diskMiB")
	if err != nil || dec.Decode(new(any)) != io.EOF || len(config) != 2 || (present && disk < 16) ||
		!validLimits(cpus, memory) {
		w.WriteHeader(400)
		return resources{}, false
	}

	return resources{cpus * 1e9, memory << 20, memory << 20, disk}, true
}

func (c container) outcome() map[string]any {
	return map[string]any{"exitCode": c.State.ExitCode, "oomKilled": c.State.OOMKilled, "startError": c.State.Error != ""}
}

func (m *manager) status(w http.ResponseWriter, ctx context.Context, c container) {
	var stats struct {
		CPUStats struct {
			CPUUsage struct {
				TotalUsage int64 `json:"total_usage"`
			} `json:"cpu_usage"`
		} `json:"cpu_stats"`
		MemoryStats struct{ Usage int64 } `json:"memory_stats"`
	}
	if c.State.Status == "running" {
		code := m.engine(ctx, "GET", "containers/"+c.ID+"/stats?stream=false&one-shot=true", nil, decode(&stats))
		if code != 200 {
			w.WriteHeader(code)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	result := c.outcome()
	if c.HostConfig.DiskMiB != 0 {
		result["diskMiB"] = c.HostConfig.DiskMiB
	}
	result["id"], result["status"] = c.ID, c.State.Status
	result["memoryMiB"], result["cpus"] = c.HostConfig.Memory>>20, c.HostConfig.NanoCPUs/1e9
	result["cpuUsageNS"], result["memoryBytes"] = stats.CPUStats.CPUUsage.TotalUsage, stats.MemoryStats.Usage
	json.NewEncoder(w).Encode(result)
}

// Only emit lifecycle metadata. Docker attributes, exec arguments, stderr
// and State.Error may all contain employee data or credentials.
func (m *manager) logs(w http.ResponseWriter, ctx context.Context, c container) {
	filters := url.QueryEscape(`{"container":["` + c.ID + `"],"event":["create","update","start","stop","restart","die","oom"]}`)
	now := time.Now()
	path := fmt.Sprintf("events?since=1&until=%d.%09d&filters=%s", now.Unix(), now.Nanosecond(), filters)
	type event struct {
		Action   string `json:"action"`
		TimeNano int64  `json:"timeNano"`
	}
	events := []event{}
	code := m.engine(ctx, "GET", path, nil, func(dec *json.Decoder) error {
		for dec.More() {
			var e event
			if err := dec.Decode(&e); err != nil {
				return err
			}
			events = append(events, e)
		}
		return nil
	})
	if code != 200 {
		w.WriteHeader(code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	result := c.outcome()
	result["events"] = events
	result["startedAt"], result["finishedAt"] = c.State.StartedAt, c.State.FinishedAt
	json.NewEncoder(w).Encode(result)
}

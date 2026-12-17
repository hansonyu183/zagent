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
	"time"
)

const owner = "com.zagent.agent"

var agentID = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,62}$")

type manager struct {
	client http.Client
	image  string
}

func New(socket, image string, isAdmin func(*http.Request) bool) http.Handler {
	m := &manager{image: image, client: http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
	mux := http.NewServeMux()
	const base = "/sandboxes/{agent}"
	mux.HandleFunc("GET "+base, m.operation("status"))
	mux.HandleFunc("POST "+base, m.operation("create"))
	mux.HandleFunc("PUT "+base, m.operation("update"))
	mux.HandleFunc("GET "+base+"/logs", m.operation("logs"))
	for _, action := range []string{"start", "stop", "restart"} {
		mux.HandleFunc("POST "+base+"/"+action, m.operation(action))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAdmin(r) {
			w.WriteHeader(403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type container struct {
	ID         string
	HostConfig resources
	Config     struct{ Labels map[string]string }
	State      struct {
		Status                string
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
}

func (m *manager) operation(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("agent")
		if !agentID.MatchString(id) {
			w.WriteHeader(400)
			return
		}
		ctx := r.Context()
		var body any
		if action == "create" || action == "update" {
			limits, ok := configuration(w, r)
			if !ok {
				return
			}
			if action == "create" {
				code := m.create(ctx, id, limits)
				if code == 200 {
					code = 201
				}
				w.WriteHeader(code)
				return
			}
			body = limits
		}
		var c container
		code := m.engine(ctx, "GET", "containers/zagent-"+id+"/json", nil, decode(&c))
		if code != 200 {
			w.WriteHeader(code)
			return
		}
		if c.Config.Labels[owner] != id {
			w.WriteHeader(409)
			return
		}
		switch action {
		case "logs":
			m.logs(w, ctx, c)
			return
		case "status":
			m.status(w, ctx, c)
			return
		}
		code = m.engine(ctx, "POST", "containers/"+c.ID+"/"+action, body, nil)
		if code == 200 {
			code = 204
		}
		w.WriteHeader(code)
	}
}

func configuration(w http.ResponseWriter, r *http.Request) (resources, bool) {
	var config struct{ CPUs, MemoryMiB int64 }
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&config) != nil || dec.Decode(new(any)) != io.EOF || config.CPUs < 1 || config.CPUs > 128 || config.MemoryMiB < 16 || config.MemoryMiB > 1048576 {
		w.WriteHeader(400)
		return resources{}, false
	}

	return resources{config.CPUs * 1e9, config.MemoryMiB << 20, config.MemoryMiB << 20}, true
}

func (m *manager) create(ctx context.Context, id string, limits resources) int {
	return m.engine(ctx, "POST", "containers/create?name=zagent-"+id, map[string]any{
		"Image": m.image, "WorkingDir": "/workspace", "Labels": map[string]string{owner: id},
		"HostConfig": struct {
			resources
			NetworkMode          string
			CapDrop, SecurityOpt []string
			Init                 bool
			PidsLimit            int
		}{
			resources: limits, NetworkMode: "none", CapDrop: []string{"ALL"},
			SecurityOpt: []string{"no-new-privileges"}, Init: true, PidsLimit: 256,
		},
	}, nil)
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
	json.NewEncoder(w).Encode(map[string]any{
		"id": c.ID, "status": c.State.Status,
		"exitCode": c.State.ExitCode, "oomKilled": c.State.OOMKilled, "startError": c.State.Error != "",
		"memoryMiB": c.HostConfig.Memory >> 20, "cpus": c.HostConfig.NanoCPUs / 1e9,
		"cpuUsageNS": stats.CPUStats.CPUUsage.TotalUsage, "memoryBytes": stats.MemoryStats.Usage,
	})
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
	json.NewEncoder(w).Encode(map[string]any{
		"events": events, "startedAt": c.State.StartedAt, "finishedAt": c.State.FinishedAt,
		"exitCode": c.State.ExitCode, "oomKilled": c.State.OOMKilled, "startError": c.State.Error != "",
	})
}

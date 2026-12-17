package recovery

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hansonyu183/zagent/internal/sandbox"
)

func (s *Service) docker(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "docker", append([]string{"-H", "unix://" + s.Socket}, args...)...)
}

// Only durable workspace files are exported. Never follow links out of a
// sandbox or use a container-supplied path as a host filesystem destination.
func excluded(name string) bool {
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		switch part {
		case "tmp", "temp", "cache", ".cache", "browser", "browser-profile", "cookies", "cookies.sqlite", "login", "session", "sessions", "auth.json", "login data", "local storage", "session storage", ".ssh", ".aws", ".docker", ".netrc", ".npmrc", ".env", "secrets", "credential", "credentials", "credentials.json", "token", "tokens", "token.json", "tokens.json", "__pycache__", "lost+found":
			return true
		}
		if strings.HasPrefix(part, ".env.") || strings.HasSuffix(part, ".key") || strings.HasSuffix(part, ".pem") {
			return true
		}
	}
	return false
}

func copyWorkspace(in io.Reader, out io.Writer, skip func(string) bool) error {
	src, dst := tar.NewReader(in), tar.NewWriter(out)
	for {
		h, err := src.Next()
		if err == io.EOF {
			return dst.Close()
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if name == "." || skip(name) {
			continue
		}
		if !filepath.IsLocal(name) || h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			return Conflict
		}
		clean := tar.Header{Name: name, Typeflag: h.Typeflag, Mode: h.Mode & 0777, Size: h.Size, Uid: h.Uid, Gid: h.Gid, ModTime: h.ModTime}
		if err = dst.WriteHeader(&clean); err != nil {
			return err
		}
		if _, err = io.Copy(dst, src); err != nil {
			return err
		}
	}
}

// A workspace archive cannot preserve changes to the writable system layer.
// Managed sandboxes use --init. Accept its complete mountpoint diff in either
// layout (/sbin may link to /usr/sbin), never a parent directory on its own.
func workspaceOnly(diff string) bool {
	lines := strings.Split(diff, "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool { return line == "" || line == "A /workspace" })
	slices.Sort(lines)
	return len(lines) == 0 ||
		slices.Equal(lines, []string{"A /sbin/docker-init", "C /sbin"}) ||
		slices.Equal(lines, []string{"A /usr/sbin/docker-init", "C /usr", "C /usr/sbin"})
}

func (s *Service) workspace(ctx context.Context, e sandbox.Environment, file string) (err error) {
	if e.Running && !e.Paused {
		if err = s.docker(ctx, "pause", e.ID).Run(); err != nil {
			return err
		}
		defer func() {
			if resume := s.docker(context.WithoutCancel(ctx), "unpause", e.ID).Run(); err == nil {
				err = resume
			}
		}()
	}
	if !e.ReadonlyRootfs {
		changes, err := s.docker(ctx, "diff", e.ID).Output()
		if err != nil {
			return err
		}
		if !workspaceOnly(string(changes)) {
			return Conflict
		}
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := s.docker(ctx, "cp", e.ID+":/workspace/.", "-")
	r, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	err = copyWorkspace(r, f, excluded)
	if err == nil {
		_, err = io.Copy(io.Discard, r)
	}
	r.Close()
	if wait := cmd.Wait(); err == nil {
		err = wait
	}
	if err != nil {
		return err
	}
	return f.Sync()
}

type manifest struct {
	Kind   string
	Agents map[string]sandbox.Environment
}

func (s *Service) capture(ctx context.Context, dir, kind, agent string) error {
	m := manifest{kind, map[string]sandbox.Environment{}}
	agents := []string{agent}
	if agent == "" {
		if err := s.dump(ctx, dir); err != nil {
			return err
		}
		if err := filepath.WalkDir(s.Assets, func(name string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 || excluded(d.Name()) {
				return Invalid
			}
			return nil
		}); err != nil {
			return err
		}
		if err := os.CopyFS(filepath.Join(dir, "assets"), os.DirFS(s.Assets)); err != nil {
			return err
		}
		data, err := s.docker(ctx, "ps", "-a", "--filter", "label=com.zagent.agent", "--format", `{{.Label "com.zagent.agent"}}`).Output()
		if err != nil {
			return err
		}
		agents = strings.Fields(string(data))
	} else {
		var metadata []byte
		if err := s.DB.QueryRow(ctx, `SELECT jsonb_build_object('agent',a,'plans',(SELECT jsonb_agg(p) FROM scheduler_plans p WHERE p.agent=a.id),
   'batches',(SELECT jsonb_agg(b) FROM scheduler_batches b WHERE b.agent=a.id)) FROM gov_agents a WHERE id=$1`, agent).Scan(&metadata); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "history.json"), metadata, 0600); err != nil {
			return err
		}
	}
	images := map[string]bool{}
	for _, id := range agents {
		e, code := sandbox.EnvironmentOf(ctx, s.Socket, id)
		if code == 404 && kind == "archive" {
			continue
		}
		if code != 200 {
			return Conflict
		}
		if err := s.workspace(ctx, e, filepath.Join(dir, id+".tar")); err != nil {
			return err
		}
		if !images[e.Image] {
			if err := s.docker(ctx, "image", "save", "-o", filepath.Join(dir, e.Image+".image"), e.Image).Run(); err != nil {
				return err
			}
			images[e.Image] = true
		}
		m.Agents[id] = e
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0600)
}

func (s *Service) populate(ctx context.Context, id, file string) error {
	cmd := s.docker(ctx, "cp", id+":/workspace/.", "-")
	r, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer r.Close()
	if err = cmd.Start(); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil || path.Clean(h.Name) != "." && path.Clean(h.Name) != "lost+found" {
			r.Close()
			cmd.Wait()
			return Conflict
		}
	}
	if _, err = io.Copy(io.Discard, r); err != nil {
		cmd.Wait()
		return err
	}
	if err = cmd.Wait(); err != nil {
		return err
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	put := s.docker(ctx, "cp", "-a", "-", id+":/workspace")
	w, err := put.StdinPipe()
	if err != nil {
		return err
	}
	if err = put.Start(); err != nil {
		return err
	}
	// Keep historical copies in the archive, but never seed native Freehand
	// settings or managed instructions before the current publication.
	err = copyWorkspace(f, w, func(name string) bool {
		return name == ".freehand/config.json" || name == ".freehand/AGENTS.md"
	})
	return errors.Join(err, w.Close(), put.Wait())
}

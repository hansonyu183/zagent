package governance

import (
	"context"
	"errors"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

// InstallPaused requires a trusted caller holding exclusive admission through
// commit. It must never be invoked on a live message path without that fence.
func InstallPaused(ctx context.Context, tx pgx.Tx, installer sandbox.FreehandInstaller, agent, container string, expected int64) (sandbox.Installation, error) {
	var empty sandbox.Installation
	c, err := resolve(ctx, tx, agent, nil)
	if err != nil {
		return empty, err
	}
	if c.DesiredVersion != expected {
		return empty, Conflict
	}
	if err := LockInstallTarget(ctx, tx, agent); err != nil {
		return empty, err
	}
	id, code := sandbox.OwnedID(ctx, installer.Socket, agent)
	if code != 200 || container != id || id == "" {
		return empty, Conflict
	}
	publication := sandbox.Publication{AgentID: agent, Framework: c.Framework, Version: expected, Digest: c.Digest, Snapshot: c.snapshot}
	receipt, err := installer.Install(ctx, tx, publication, c.Model)
	if err != nil {
		return empty, err
	}
	if receipt.AgentID != agent || receipt.ContainerID != container || receipt.Image != installer.Image ||
		receipt.Framework != c.Framework || receipt.FrameworkVersion != installer.FrameworkVersion ||
		receipt.InstalledVersion != expected || receipt.Digest != c.Digest || receipt.Model != c.Model ||
		!receipt.Valid || !receipt.Loaded {
		return empty, Conflict
	}
	_, err = tx.Exec(ctx, `INSERT INTO gov_loads(agent,container_id,version,digest,framework_version) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(agent) DO UPDATE SET container_id=$2,version=$3,digest=$4,framework_version=$5`, agent, container, expected, c.Digest, receipt.FrameworkVersion)
	if err != nil {
		return empty, err
	}
	return receipt, nil
}

// LockInstallTarget serializes target authorization with disable and unbinding.
func LockInstallTarget(ctx context.Context, tx pgx.Tx, agent string) error {
	var owner string
	err := tx.QueryRow(ctx, "SELECT coalesce(owner_id,'') FROM gov_agents WHERE id=$1 AND enabled FOR NO KEY UPDATE", agent).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return Forbidden
	}
	if err != nil {
		return err
	}
	if owner != "" {
		tag, e := tx.Exec(ctx, "SELECT 1 FROM gov_agents WHERE id=$1 AND owner_id IS NULL AND enabled FOR SHARE", owner)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return Forbidden
		}
	}

	return nil
}

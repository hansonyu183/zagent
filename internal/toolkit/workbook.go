package toolkit

import (
	"context"

	"github.com/hansonyu183/zagent/internal/governance"
	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

const DXExcel = "dx-excel"
const DXTarget = "finance.xlsx"

func (l Library) DXAvailable(ctx context.Context, agent, container string) bool {
	_, err := l.use(ctx, client{sandbox: agent, container: container}, "inspect", DXExcel, nil)
	return err == nil
}

// Only the trusted online adapter can supply the pinned container and report.
// HTTP and sandbox callers cannot substitute their own rows or target.
func (l Library) WriteDX(ctx context.Context, agent, container string, report []byte) (Receipt, error) {
	result, err := l.use(ctx, client{sandbox: agent, container: container}, "call", DXExcel, report)
	if err != nil {
		return Receipt{}, err
	}
	return result.(Receipt), nil
}

func (l Library) canWriteDX(ctx context.Context, tx pgx.Tx, agent, container string, i Install) bool {
	if container == "" || i.Mode != "sandbox" || i.Container != container {
		return false
	}
	id, code := sandbox.OwnedID(ctx, l.Runtime.Socket, agent)
	if code != 200 || id != container {
		return false
	}
	decision, err := governance.CheckPolicy(ctx, tx, governance.Check{Agent: agent, Resource: "document:workspace:" + DXTarget + ":create"})
	return err == nil && decision.(map[string]string)["decision"] == "allow"
}

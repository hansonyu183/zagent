package toolkit

import (
	"context"
	"encoding/json"

	"github.com/hansonyu183/zagent/internal/sandbox"
)

// RunClient connects a host-selected client in a network-disabled sandbox
// to toolhost via Docker stdio. Only the trusted host chooses the command.
func (l Library) RunClient(ctx context.Context, agent string, argv []string) error {
	if len(argv) == 0 {
		return invalid
	}
	id, code := sandbox.OwnedID(ctx, l.Runtime.Socket, agent)
	if code != 200 {
		return denied
	}
	return sandbox.ServeClient(ctx, l.Runtime.Socket, id, argv, func(line []byte) (any, error) {
		var q struct{ Action, Tool, Input string }
		if json.Unmarshal(line, &q) != nil {
			return nil, invalid
		}
		c := client{sandbox: agent}
		if q.Tool == Nextcloud && q.Action != "inspect" && len(q.Input) <= maxInput {
			c.container = id
		}
		data, e := l.use(ctx, c, q.Action, q.Tool, []byte(q.Input))
		return map[string]any{"code": Code(e), "data": data}, nil
	})
}

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/hansonyu183/zagent/integrations/oit/authority"
	"github.com/hansonyu183/zagent/internal/endpoint"
	"github.com/hansonyu183/zagent/internal/oit"
)

// Original comes only from the owner of the original oit-tools execution.
// Preserve Login and Check as supplied for the tool's digest reconciliation.
type AAOriginal struct {
	Agent, Ledger, Operator string
	Login, Check            json.RawMessage
}

var effects = map[string]string{
	"create-from-aa": "引用采购订单创建收货草稿",
	"edit":           "修改收货数量",
	"send":           "送审收货单",
	"withdraw":       "撤回收货单送审",
	"approve":        "审核收货单，影响库存和应付",
	"unapprove":      "反审核收货单，撤回审核产生的库存和应付影响",
}

// ReviewAA only accepts an ID returned by the tool's original-key reconciliation.
// No request carries a choice, password or confirmation ID.
func ReviewAA(d authority.Client, ctx context.Context, o AAOriginal, key ed25519.PrivateKey,
	waiting func() (string, error), choose func(context.Context, string) (string, string, error), submit func(string, string)) error {
	var login struct {
		Data struct{ Token, CSRFToken string }
	}
	var q oit.AACheck
	if json.Unmarshal(o.Login, &login) != nil || json.Unmarshal(o.Check, &q) != nil || q.Phase != "permission" || effects[q.Action] == "" || q.Before != nil {
		return authority.ErrInvalidInput
	}
	r := (&http.Request{Method: http.MethodPost, Header: make(http.Header)}).WithContext(ctx)
	r.Header.Set("X-OIT-Ledger", o.Ledger)
	r.Header.Set("Authorization", "Bearer "+login.Data.Token)
	r.Header.Set("X-CSRF-Token", login.Data.CSRFToken)
	actor, err := d.OnlineActor(r)
	if err != nil || actor.Operator != o.Operator {
		return authority.ErrForbidden
	}
	id, err := waiting()
	if err != nil || !endpoint.ConfirmationID.MatchString(id) {
		return authority.ErrForbidden
	}
	view := fmt.Sprintf("\nOIT 员工操作确认 %s\n账套 %q  操作员 %q  Agent %q\n%s (%s)\n来源 AA %q  ID %d  行 %d\n目标 AB %q\n", id, o.Ledger, o.Operator, o.Agent, effects[q.Action], q.Action, q.SourceNumber, q.SourceID, q.SourceItemID, q.Number)
	if q.ID != 0 {
		view += fmt.Sprintf("目标 ID %d  原版本 %q\n", q.ID, q.Baseline)
	}
	if q.Date != "" {
		view += fmt.Sprintf("日期 %q\n", q.Date)
	}
	if q.Quantity != "" {
		view += fmt.Sprintf("数量 %q\n", q.Quantity)
	}
	choice, password, err := choose(ctx, view)
	if err != nil {
		return err
	}
	again, err := waiting()
	if err != nil || again != id {
		return authority.ErrForbidden
	}
	proof, err := d.SignConfirmation(r, authority.EmployeeAction{ID: id, Choice: choice, Password: password}, key)
	if err != nil {
		return err
	}
	submit(id, proof)
	return nil
}

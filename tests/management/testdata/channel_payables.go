package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hansonyu183/oit-go/internal/firstsend"
	"github.com/hansonyu183/oit-go/internal/usecase"
	"github.com/jackc/pgx/v5"
)

func exercisePayables(deps Dependencies, router http.Handler) {
	login := httptest.NewRequest("POST", apiRoot+"/_session/signin", strings.NewReader(`{"ledgerId":"trial","identifier":"worker","password":"abc123"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set(browserLedgerHeader, "trial")
	login.Header.Set(browserModelHeader, browserModelVersion)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, login)
	var session struct {
		browserEnvelope[browserSession]
		Model string `json:"model"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &session) != nil || session.Code != 0 || w.Header().Get(browserModelHeader) != browserModelVersion || session.Data.Routes["report:ds_012"] != "rep_ds/ds_ds_012" {
		log.Fatal("browser sign-in or report route failed")
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set(browserLedgerHeader, "trial")
	r.Header.Set("Authorization", "Bearer "+session.Data.Token)
	r.Header.Set("X-CSRF-Token", session.Data.CSRFToken)
	server := httptest.NewServer(router)
	tool := exec.Command(filepath.Join(filepath.Dir(os.Args[0]), "oit-tools"), "-payables", "alice", "trial", "worker")
	for _, name := range []string{"PATH", "PGHOST", "PGUSER", "PGDATABASE", "OIT_RELEASE_REPO", "ZAGENT_PAYABLES_SOCKET"} {
		tool.Env = append(tool.Env, name+"="+os.Getenv(name))
	}
	tool.Env = append(tool.Env, "OIT_URL="+server.URL)
	in, err := tool.StdinPipe()
	if err != nil {
		log.Fatal(err)
	}
	out, err := tool.StdoutPipe()
	if err != nil || tool.Start() != nil {
		log.Fatal("tool start failed")
	}
	session.Model = w.Header().Get(browserModelHeader)
	var catalog struct {
		State string
		Tools []string
	}
	if json.NewEncoder(in).Encode(session) != nil || json.NewDecoder(out).Decode(&catalog) != nil || catalog.State != "ok" || !slices.Equal(catalog.Tools, []string{"rep_ds.ds_012.query"}) {
		log.Fatal("tool sign-in failed ", catalog.State)
	}
	runChannel(deps, r)
	in.Close()
	if tool.Wait() != nil {
		log.Fatal("tool stopped unexpectedly")
	}
	server.Close()
	os.Exit(0)
}

func (run *channelRun) scenario() {
	_, rev := payableDefinition()
	body := fmt.Sprintf(`{"revision":"%s","executionId":"test","parameters":{"supplier":{"checked":true,"value":"S1"},"due_through":{"checked":true,"value":"2026-01-31"}}}`, rev)
	form := httptest.NewRequest("POST", "/", strings.NewReader(body))
	form.Header.Set("Content-Type", "application/json")
	q, err := payableInput(httptest.NewRecorder(), form)
	if err != nil || !q.DueOnly || q.Supplier != "S1" || q.AsOf != "2026-01-31" {
		log.Fatal("invalid report filters")
	}
	input := firstsend.Request{Entry: "business", ClientRequestID: "payable", Text: "核对应付 cold-marker", Context: firstsend.Context{Filters: &firstsend.PayableFilters{Ledger: "trial", Report: "ds_012", Supplier: q.Supplier, DueThrough: q.AsOf}}}
	checks := run.host.TrackPayables()
	first := run.send(input, "probe status wake probe deliver read")
	input.Entry = "chat"
	if first.State != "completed" || first.Reply != "recorded" || run.send(input, "probe read") != first {
		log.Fatal("unexpected filter receipt")
	}
	ctx := run.request.Context()
	ledger, err := pgx.Connect(ctx, "dbname=ledger")
	if err != nil {
		log.Fatal(err)
	}
	defer ledger.Close(ctx)
	result, err := ledger.Exec(ctx, "DELETE FROM isolated.mup_role_priv WHERE priv_obj_id='ebm_rep.pay'")
	if err != nil || result.RowsAffected() != 1 {
		log.Fatal("revocation failed")
	}
	run.steps = nil
	if got, err := run.channel.Dispatch(run.request, run.deps, input); !errors.Is(err, usecase.ErrForbidden) || got != (ChannelReceipt{}) || len(run.steps) != 0 {
		log.Fatal("channel failed to deny ", err)
	}
	target, err := run.host.Probe(ctx, "trial", "worker")
	if err != nil || target == nil {
		log.Fatal("receiver unavailable")
	}
	if reply, err := target.Read(ctx, first.MessageID, first.ConversationID, run.lastRead); err == nil || reply != "" || run.host.Calls != 1 || !slices.Equal(*checks, []bool{true, true, true, false}) {
		log.Fatal("unexpected source checks ", *checks)
	}
}

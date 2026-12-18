// Compiled only in the disposable integration tree.
package oit

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/hansonyu183/zagent/tests/oit"
)

func TestRatedAB(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	west := database(t, "_west")
	_, err := west.Exec(ctx, `
        SET search_path=isolated;
        INSERT INTO mup_user SELECT 'load'||i,state,is_admin,pwd,'Load'||i,ask_chg_pwd
            FROM mup_user CROSS JOIN generate_series(0,9) i WHERE user_id='worker';
        INSERT INTO mup_user_role SELECT 'load'||i,'buyer' FROM generate_series(0,9) i;
        INSERT INTO ebs_v SELECT i,'AB-'||i,'AB','20260102','A','load'||(i-10) FROM generate_series(10,19) i;
        INSERT INTO ebs_vr SELECT i,'S1','W','CNY',i+0.25 FROM generate_series(10,19) i;
        INSERT INTO ebs_vr_item SELECT i,1,'P1',1,'U',i+0.25,i+0.25,NULL,NULL FROM generate_series(10,19) i;
    `)
	must(t, err)
	key := randomKey(t)
	service, err := NewToolService(ctx, toolDB(t), oittest.Server, key, oittest.CallerKey)
	must(t, err)
	numbers := map[string]string{}
	for i := 0; i < 10; i++ {
		agent := fmt.Sprintf("load%d", i)
		numbers[agent] = fmt.Sprintf("AB-%d", 10+i)
		b := Binding{agent, Identity{"west", agent}}
		c := oittest.LoginAs(t, b.Ledger, b.Operator)
		must(t, service.Reserve(ctx, b, User, true))
		must(t, service.Connect(ctx, b, c.Token))
		must(t, service.Authorize(ctx, b, c.Token, c.CSRF))
	}

	// Only the tools traverse this counter. The independent API goes directly to oit-go.
	target, err := url.Parse(oittest.Server)
	must(t, err)
	proxy := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	reads := map[string]int{}
	const prefix = "/api/v1/sup/v_ab/by-number/"
	counter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, prefix) {
			mu.Lock()
			reads[strings.TrimPrefix(r.URL.Path, prefix)]++
			mu.Unlock()
		}
		proxy.ServeHTTP(w, r)
	}))
	defer counter.Close()

	driver := exec.CommandContext(ctx, "python3", "-B", "../../tests/scheduler/query.py")
	driver.Stderr = os.Stderr
	out, err := driver.StdoutPipe()
	must(t, err)
	must(t, driver.Start())
	defer func() {
		if driver.ProcessState == nil {
			driver.Wait()
		}
	}()
	dec := json.NewDecoder(out)
	var boxes map[string]string
	must(t, dec.Decode(&boxes))
	socket := os.Getenv("ZAGENT_SOCKET")
	var wg sync.WaitGroup
	for agent := range numbers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, code := sandbox.OwnedID(ctx, socket, agent)
			if code != 200 || id != boxes[agent] {
				t.Error("wrong sandbox")
				return
			}
			calls := 0
			err := sandbox.ServeClient(ctx, socket, id, []string{"sh", "-ec", `cat request; read -r reply; printf '%s\n' "$reply" > tmp-result; mv tmp-result result`}, func(line []byte) (any, error) {
				calls++
				tool := exec.CommandContext(ctx, os.Getenv("ZA39_BIN")+"/oit-tools", agent)
				tool.Env = append(toolEnv(), "OIT_URL="+counter.URL, "OIT_DELEGATION_KEY="+oittest.CallerKey, "ZAGENT_OIT_SEAL_KEY="+hex.EncodeToString(key))
				tool.Stdin = bytes.NewReader(line)
				data, err := tool.Output()
				return json.RawMessage(data), err
			})
			if err != nil || calls != 1 {
				t.Errorf("%s calls=%d err=%v", agent, calls, err)
			}
		}()
	}
	wg.Wait()
	var raw json.RawMessage
	must(t, dec.Decode(&raw))
	must(t, driver.Wait())
	var result struct {
		Batches []struct {
			Agent string
			Reply toolReply
		}
	}
	must(t, json.Unmarshal(raw, &result))
	for _, row := range result.Batches {
		number := numbers[row.Agent]
		amount := oittest.RatedAmount(t, west, row.Agent, number)
		want := Receipt{Identity{"west", row.Agent}, number, amount}
		if row.Reply.State != "ok" || len(row.Reply.Rows) != 1 || row.Reply.Rows[0] != want {
			t.Fatal("incorrect sandbox reply")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reads) != 10 {
		t.Fatal("unexpected AB request set")
	}
	for _, number := range numbers {
		if reads[number] != 1 {
			t.Fatal("missing or duplicate tool read")
		}
	}
	t.Logf("rated AB %s", raw)
}

// oit-desk is the trusted local parent of the dedicated employee binary.
package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hansonyu183/zagent/integrations/oit"
	"github.com/hansonyu183/zagent/integrations/oit/firstsend"
	"golang.org/x/term"
)

type account struct{ Ledger, Operator string }
type record struct {
	account
	Input firstsend.Request
}
type session struct{ Token, CSRFToken string }

var unavailable = errors.New("员工宿主未就绪")
var denied = errors.New("无法验证在线本人")
var uncertain = errors.New("回执未确认，请用原记录恢复，勿新建重投")

func main() {
	binary := flag.String("employee", "", "absolute path to trusted employee binary")
	config := flag.String("config", "", "ledger configuration")
	host := flag.String("employee-host", "", "private employee settings")
	path := flag.String("record", "", "private request file")
	resume := flag.Bool("resume", false, "reuse a saved request")
	flag.Parse()
	if !filepath.IsAbs(*binary) || *config == "" || *host == "" || *path == "" || !term.IsTerminal(0) || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*binary, *config, *host, *path, *resume); err != nil {
		fmt.Fprintln(os.Stdin, err)
		os.Exit(1)
	}
}

func run(binary, config, host, path string, resume bool) error {
	tty := term.NewTerminal(os.Stdin, "")
	var ledger, operator, password string
	if err := interactive(func() error {
		var err error
		tty.SetPrompt("账套 > ")
		ledger, err = tty.ReadLine()
		if err != nil || ledger == "" {
			return denied
		}
		tty.SetPrompt("操作员 > ")
		operator, err = tty.ReadLine()
		if err != nil || operator == "" {
			return denied
		}
		password, err = tty.ReadPassword("OIT 口令 > ")
		if err != nil || password == "" {
			return denied
		}

		return nil
	}); err != nil {
		return err
	}
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return unavailable
	}
	syscall.CloseOnExec(pair[0])
	syscall.CloseOnExec(pair[1])
	parent, child := os.NewFile(uintptr(pair[0]), "desk"), os.NewFile(uintptr(pair[1]), "employee")
	cmd := exec.Command(binary, "-config", config, "-employee-host", host)
	cmd.Stdin = child
	logs, err := cmd.StderrPipe()
	if err != nil || cmd.Start() != nil {
		child.Close()
		parent.Close()
		return unavailable
	}
	child.Close()
	defer func() { parent.Close(); cmd.Wait() }()
	line, err := bufio.NewReader(logs).ReadString('\n')
	if err != nil {
		return unavailable
	}
	go io.Copy(io.Discard, logs)
	_, address, ok := strings.Cut(strings.TrimSpace(line), "OIT listening on ")
	addr, err := netip.ParseAddrPort(address)
	if !ok || err != nil || !addr.Addr().IsLoopback() {
		return unavailable
	}
	var r record
	var auth session
	err = interactive(func() error {
		var e error
		if auth, r.account, e = login(addr, ledger, operator, password); e != nil {
			return e
		}
		if resume {
			if e = restore(path, &r); e != nil {
				return e
			}
		} else {
			if r.Input, e = compose(tty, r.Ledger); e != nil {
				return e
			}
		}
		ref, _ := json.Marshal(r.Input.Context)
		if _, e = fmt.Fprintf(tty, "账套 %q  本人 %q  入口 %q  会话 %q\n引用 %q\n正文 %q\n请求键 %q\n", r.Ledger, r.Operator, r.Input.Entry, r.Input.ConversationID, string(ref), r.Input.Text, r.Input.ClientRequestID); e != nil {
			return unavailable
		}
		tty.SetPrompt("输入「发送」提交或核对本次交办，其他输入取消 > ")
		answer, e := tty.ReadLine()
		if e != nil || answer != "发送" {
			return errors.New("已取消")
		}
		if !resume {
			return save(path, r)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return exchange(parent, os.Stdin, r, auth)
}

func exchange(stream io.ReadWriter, display io.Writer, r record, auth session) error {
	if json.NewEncoder(stream).Encode(struct {
		Ledger string
		session
		Input firstsend.Request
	}{r.Ledger, auth, r.Input}) != nil {
		return uncertain
	}
	var result struct {
		employee.ChannelReceipt
		Error string
	}
	if json.NewDecoder(stream).Decode(&result) != nil {
		return uncertain
	}
	fmt.Fprintf(display, "消息 %q  会话 %q\n", result.MessageID, result.ConversationID)
	switch result.Error {
	case "pending":
		return errors.New("本人入口尚未就绪，请稍后用原记录恢复")
	case "denied":
		return errors.New("当前身份或权限不允许")
	case "conflict":
		return errors.New("请求与原记录冲突")
	case "invalid":
		return errors.New("请求无效")
	case "":
		if result.State != "" && result.MessageID != "" && result.ConversationID != "" {
			fmt.Fprintf(display, "状态 %q\n回复 %q\n", result.State, result.Reply)
			return nil
		}
	}
	return uncertain
}

func interactive(f func() error) error {
	state, err := term.MakeRaw(0)
	if err != nil {
		return unavailable
	}
	defer term.Restore(0, state)
	return f()
}

// No proxy, redirects, alternate origin or reconnection after the password prompt.
func login(addr netip.AddrPort, ledger, operator, password string) (session, account, error) {
	var s session
	var who account
	c, err := net.DialTimeout("tcp", addr.String(), 5*time.Second)
	if err != nil {
		return s, who, unavailable
	}
	defer c.Close()
	reader := bufio.NewReader(c)
	call := func(method, path string, body []byte, target any) bool {
		req, err := http.NewRequest(method, "http://"+c.RemoteAddr().String()+"/api/v1/_session"+path, bytes.NewReader(body))
		if err != nil {
			return false
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-OIT-Client", "service")
		req.Header.Set("X-OIT-Ledger", ledger)
		if s.Token != "" {
			req.Header.Set("Authorization", "Bearer "+s.Token)
			req.Header.Set("X-CSRF-Token", s.CSRFToken)
		}
		if c.SetDeadline(time.Now().Add(10*time.Second)) != nil || req.Write(c) != nil {
			return false
		}
		resp, err := http.ReadResponse(reader, req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(target) == nil
	}
	body, _ := json.Marshal(map[string]string{"operator": operator, "password": password})
	if !call("POST", "/signin", body, &s) || s.Token == "" || s.CSRFToken == "" || !call("GET", "", nil, &who) || who.Ledger != ledger || who.Operator == "" {
		return s, who, denied
	}
	return s, who, nil
}

func compose(t *term.Terminal, ledger string) (firstsend.Request, error) {
	q := firstsend.Request{ClientRequestID: rand.Text(), Entry: "business"}
	var err error
	ask := func(prompt string) string {
		if err != nil {
			return ""
		}
		t.SetPrompt(prompt + " > ")
		var line string
		line, err = t.ReadLine()
		return line
	}
	document := func() firstsend.Document {
		return firstsend.Document{Ledger: ledger, Type: "AB", Number: ask("收货单号")}
	}
	switch ask("1 聊天  2 业务文本  3 收货单  4 选中收货单  5 应付筛选") {
	case "1":
		q.Entry = "chat"
	case "2":
	case "3":
		d := document()
		q.Context.Document = &d
	case "4":
		var rows firstsend.Selection
		for len(rows) < firstsend.MaxSelection {
			id := ask("收货 ID，空行结束")
			if id == "" {
				break
			}
			rows = append(rows, firstsend.Selected{ID: id, Document: document()})
		}
		q.Context.Selection = &rows
	case "5":
		q.Context.Filters = &firstsend.PayableFilters{Ledger: ledger, Report: "ds_012", Supplier: ask("供应商编号"), DueThrough: ask("计划付款截至日 YYYY-MM-DD")}
	default:
		return q, errors.New("未选择入口")
	}
	q.ConversationID = ask("续聊会话 ID，新会话留空")
	q.Text = ask("交办内容")
	if err != nil || strings.TrimSpace(q.Text) == "" {
		return q, errors.New("未输入交办内容")
	}
	return q, nil
}

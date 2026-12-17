package oit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func deployExcel(t *testing.T, b Binding) {
	t.Setenv("ZAGENT_TOOL_DIRECTORY", t.TempDir()+"/directory")
	_, port, password := managementProcess(t, "ZAGENT_SOCKET="+os.Getenv("ZA43_SOCKET"), "ZAGENT_IMAGE=za43:freehand")
	cmd := exec.Command("python3", "-B", "-m", "tests.oit.excel_install", port, b.Agent, b.Ledger, b.Operator)
	cmd.Dir = "../.."
	cmd.Stdin = bytes.NewBufferString(password)
	cmd.Stderr = os.Stderr
	must(t, cmd.Run())
}

func checkWorkbook(t *testing.T, db *pgxpool.Pool, turn agentTurn, mode string) {
	docker := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command("docker", append([]string{"exec", os.Getenv("ZA43_FREEHAND")}, args...)...)
		out, err := cmd.Output()
		must(t, err)
		return out
	}
	if !slices.Equal(turn("excel", "", nil, 200).Tools, []string{"dx-excel"}) {
		t.Fatal("missing Excel tool")
	}
	args := map[string]string{"target": "finance.xlsx", "through": "20261216"}
	var proof struct{ Target, SHA256 string }
	must(t, json.Unmarshal(turn("excel", "dx-excel", args, 200).Result, &proof))
	data := docker("cat", "/workspace/finance.xlsx")
	if proof.Target != "finance.xlsx" || proof.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatal("workbook receipt")
	}
	check := exec.Command("python3", "-I", "../../tests/oit/payables_xlsx.py")
	check.Env = []string{"PATH=" + os.Getenv("PATH"), "PGHOST=" + os.Getenv("PGHOST"), "PGDATABASE=" + os.Getenv("ZA39_DATABASE") + "_east"}
	check.Stdin = bytes.NewReader(data)
	check.Stdout, check.Stderr = os.Stdout, os.Stderr
	must(t, check.Run())
	if mode == "--summary" {
		return
	}
	args["target"] = "../elsewhere.xlsx"
	turn("excel", "dx-excel", args, 400)
	if !bytes.Equal(data, docker("cat", "/workspace/finance.xlsx")) {
		t.Fatal("changed workbook")
	}
	// Leave the requested name free so O_EXCL cannot mask a missed policy check.
	docker("mv", "/workspace/finance.xlsx", "/workspace/original.xlsx")
	_, err := db.Exec(context.Background(), `UPDATE gov_templates SET rules=rules-'document:workspace:finance.xlsx:create' WHERE name='reader'`)
	must(t, err)
	turn("excel", "", nil, 403)
	args["target"] = "finance.xlsx"
	turn("excel", "dx-excel", args, 403)
	if string(docker("find", "/workspace", "/tmp", "-name", "*.xlsx")) != "/workspace/original.xlsx\n" || !bytes.Equal(data, docker("cat", "/workspace/original.xlsx")) {
		t.Fatal("unauthorized write or copy")
	}
	var calls []string
	must(t, db.QueryRow(context.Background(), `SELECT array_agg(outcome ORDER BY id) FROM tool_history WHERE agent='buyer' AND tool='dx-excel' AND action='call'`).Scan(&calls))
	if !slices.Equal(calls, []string{"ok", "not authorized"}) {
		t.Fatal("unexpected Excel audit", calls)
	}
	t.Log("Excel target denied, no alternate workbook")
}

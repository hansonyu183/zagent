package governance

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"os"

	"github.com/hansonyu183/zagent/internal/sandbox"
	"github.com/jackc/pgx/v5"
)

type Key struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Secret   string `json:"secret"`
}

func vault() (cipher.AEAD, error) {
	key, err := hex.DecodeString(os.Getenv("ZAGENT_VAULT_KEY"))
	if err != nil || len(key) != 32 {
		return nil, Conflict
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func SaveKey(ctx context.Context, tx pgx.Tx, k Key) (any, error) {
	if !sandbox.ValidAgentID(k.ID) || k.Provider == "" || k.Account == "" || k.Secret == "" {
		return nil, Invalid
	}
	box, err := vault()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := box.Seal(nonce, nonce, []byte(k.Secret), []byte(k.ID))
	var version int64
	err = tx.QueryRow(ctx, `INSERT INTO gov_keys(id,provider,account,sealed) VALUES ($1,$2,$3,$4)
 ON CONFLICT(id) DO UPDATE SET sealed=excluded.sealed,version=gov_keys.version+1
 WHERE gov_keys.provider=excluded.provider AND gov_keys.account=excluded.account RETURNING version`, k.ID, k.Provider, k.Account, sealed).Scan(&version)
	return map[string]int64{"version": version}, err
}

type KeyID struct {
	ID string `json:"id"`
}

func Revoke(ctx context.Context, tx pgx.Tx, k KeyID) (any, error) {
	var version int64
	err := tx.QueryRow(ctx, `UPDATE gov_keys SET sealed=NULL,version=version+1 WHERE id=$1 AND sealed IS NOT NULL RETURNING version`, k.ID).Scan(&version)
	return map[string]int64{"version": version}, err
}

type Model struct {
	Agent       string `json:"agent"`
	Key         string `json:"key"`
	Model       string `json:"model"`
	Rate        int64  `json:"rate"`
	Alternative string `json:"alternative"`
	LowerRate   int64  `json:"lowerRate"`
	SwitchAt    int64  `json:"switchAt"`
}

func Configure(ctx context.Context, tx pgx.Tx, m Model) (any, error) {
	if m.Model == "" || m.Rate <= 0 || m.Rate > 1e9 {
		return nil, Invalid
	}
	if m.Alternative != "" || m.SwitchAt != 0 || m.LowerRate != 0 {
		if m.Alternative == "" || m.Alternative == m.Model || m.SwitchAt <= 0 || m.LowerRate <= 0 || m.LowerRate >= m.Rate {
			return nil, Invalid
		}
	}
	if err := tx.QueryRow(ctx, "SELECT 1 FROM gov_agents WHERE id=$1 FOR UPDATE", m.Agent).Scan(nil); err != nil {
		return nil, err
	}
	var ready bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM gov_keys WHERE id=$1 AND sealed IS NOT NULL)
 AND NOT EXISTS(SELECT FROM gov_usage WHERE agent=$2 AND active)`, m.Key, m.Agent).Scan(&ready)
	if err != nil {
		return nil, err
	}
	if !ready {
		return nil, Conflict
	}
	_, err = tx.Exec(ctx, `INSERT INTO gov_models VALUES($1,$2,$3,$4,$5,$6,$7,false)
 ON CONFLICT(agent) DO UPDATE SET key_id=$2,model=$3,rate=$4,alternative=$5,lower_rate=$6,switch_at=$7,switched=false`, m.Agent, m.Key, m.Model, m.Rate, m.Alternative, m.LowerRate, m.SwitchAt)
	return m, err
}

type Scope struct {
	Scope string `json:"scope"`
}
type Metrics struct {
	Cost     int64 `json:"cost"`
	Tokens   int64 `json:"tokens"`
	Requests int64 `json:"requests"`
}
type Limits struct {
	Scope      string  `json:"scope"`
	Day        Metrics `json:"day"`
	Month      Metrics `json:"month"`
	Concurrent int64   `json:"concurrent"`
	Warn       int64   `json:"warn"`
}

func SetLimits(ctx context.Context, tx pgx.Tx, l Limits) (any, error) {
	if !validScope(l.Scope) || l.Concurrent < 0 || l.Warn < 0 || l.Warn > 100 {
		return nil, Invalid
	}
	for _, m := range []Metrics{l.Day, l.Month} {
		if m.Cost < 0 || m.Tokens < 0 || m.Requests < 0 {
			return nil, Invalid
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO gov_limits VALUES($1,$2) ON CONFLICT(scope) DO UPDATE SET limits=$2`, l.Scope, l)
	return l, err
}

type Usage struct {
	Day        Metrics `json:"day"`
	Month      Metrics `json:"month"`
	Concurrent int64   `json:"concurrent"`
	Limits     Limits  `json:"limits"`
	Alert      string  `json:"alert"`
}

func usage(ctx context.Context, tx pgx.Tx, scope string) (Usage, error) {
	var u Usage
	err := tx.QueryRow(ctx, `WITH entries AS (
 SELECT tokens,rate,active,started>=date_trunc('day',now(),'Asia/Shanghai') AS today,
 started>=date_trunc('month',now(),'Asia/Shanghai') AS this_month FROM gov_usage
 WHERE $1='enterprise' OR 'department:'||department=$1 OR 'agent:'||agent=$1)
 SELECT coalesce(sum(tokens*rate) FILTER(WHERE today),0),coalesce(sum(tokens) FILTER(WHERE today),0),count(*) FILTER(WHERE today),
 coalesce(sum(tokens*rate) FILTER(WHERE this_month),0),coalesce(sum(tokens) FILTER(WHERE this_month),0),count(*) FILTER(WHERE this_month),
 count(*) FILTER(WHERE active),coalesce((SELECT limits FROM gov_limits WHERE scope=$1),'{}'),
 coalesce((SELECT reason FROM gov_alerts WHERE scope=$1),'') FROM entries`, scope).Scan(&u.Day.Cost, &u.Day.Tokens, &u.Day.Requests, &u.Month.Cost, &u.Month.Tokens, &u.Month.Requests, &u.Concurrent, &u.Limits, &u.Alert)
	u.Limits.Scope = scope
	return u, err
}
func Report(ctx context.Context, tx pgx.Tx, q Scope) (any, error) {
	if !validScope(q.Scope) {
		return nil, Invalid
	}
	return usage(ctx, tx, q.Scope)
}

const currentModel = `CASE WHEN m.switched THEN m.alternative ELSE m.model END`

func Inventory(ctx context.Context, tx pgx.Tx, _ struct{}) (any, error) {
	rows, err := tx.Query(ctx, `SELECT k.id,k.provider,k.account,k.version,k.sealed IS NULL AS revoked,m.agent,
 CASE WHEN k.sealed IS NULL THEN NULL ELSE `+currentModel+` END AS model
 FROM gov_keys k LEFT JOIN gov_models m ON m.key_id=k.id ORDER BY k.id,m.agent`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToMap)
}

func Alerts(ctx context.Context, tx pgx.Tx, _ struct{}) (any, error) {
	rows, err := tx.Query(ctx, "SELECT scope AS id,reason,updated FROM gov_alerts WHERE reason<>'' ORDER BY updated DESC")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToMap)
}

package core

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/trdSystemDev/cais/internal/databases"
)

// QueryRequest pede uma instrucao SQL num database criado pelo cais: so
// dados (SELECT; com Write, INSERT, UPDATE ou DELETE), uma por vez, com o
// usuario do app. Estrutura (CREATE, ALTER, DROP...) e recusada.
type QueryRequest struct {
	Engine   string `json:"engine"`
	Database string `json:"database"`
	SQL      string `json:"sql"`
	Write    bool   `json:"write,omitempty"`
	// MaxRows e o maximo de linhas devolvidas (0: 100; ate 1000).
	MaxRows int `json:"max_rows,omitempty"`
}

// QueryResult e o resultado de uma instrucao.
type QueryResult struct {
	// Statement e o tipo da instrucao (SELECT, UPDATE...).
	Statement string   `json:"statement"`
	Columns   []string `json:"columns,omitempty"`
	// Rows sao as linhas, cada valor como texto (null e NULL).
	Rows [][]*string `json:"rows,omitempty"`
	// Truncated: havia mais linhas que MaxRows (use LIMIT/WHERE).
	Truncated bool `json:"truncated,omitempty"`
	// Affected e quantas linhas a escrita mudou.
	Affected *int64 `json:"affected,omitempty"`
}

// defaultQueryRows e o MaxRows quando nao vem.
const defaultQueryRows = 100

// QueryDatabase roda a instrucao no database, como o usuario do app.
func (c *Core) QueryDatabase(ctx context.Context, req QueryRequest) (QueryResult, error) {
	switch {
	case req.MaxRows == 0:
		req.MaxRows = defaultQueryRows
	case req.MaxRows < 0 || req.MaxRows > databases.MaxQueryRows:
		return QueryResult{}, fmt.Errorf("max_rows vai de 1 a %d", databases.MaxQueryRows)
	}
	e, err := databases.Get(req.Engine)
	if err != nil {
		return QueryResult{}, err
	}
	st, err := databases.ParseStatement(e.Name, req.SQL, req.Write)
	if err != nil {
		return QueryResult{}, err
	}
	_, pw, err := c.dbCredentials(e.Name, req.Database)
	if err != nil {
		return QueryResult{}, err
	}
	args, input, err := databases.QueryCommand(e, req.Database, []byte(pw), st, req.Write, req.MaxRows)
	if err != nil {
		return QueryResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	l := c.deps.Logger.With("acao", "consulta", "banco", e.Name, "database", req.Database, "instrucao", st.Kind, "escrita", req.Write)
	start := time.Now()
	out, err := c.deps.ExecInput(ctx, e.Container, input, args...)
	if err != nil {
		err = queryError(e.Name, err)
		l.Warn("consulta falhou", "erro", err)
		return QueryResult{Statement: st.Kind}, err
	}
	parsed, err := databases.ParseQueryOutput(e.Name, out, req.Write)
	if err != nil {
		return QueryResult{Statement: st.Kind}, err
	}
	res := QueryResult{Statement: st.Kind, Columns: parsed.Columns, Rows: parsed.Rows, Affected: parsed.Affected}
	if len(res.Rows) > req.MaxRows {
		res.Rows, res.Truncated = res.Rows[:req.MaxRows], true
	}
	attrs := []any{"linhas", len(res.Rows), "duracao", time.Since(start).Round(time.Millisecond)}
	if res.Affected != nil {
		attrs = append(attrs, "alteradas", *res.Affected)
	}
	// o SQL nao vai pro log: pode ter dado pessoal
	l.Info("consulta", attrs...)
	return res, nil
}

// dbError acha a mensagem do banco no erro do docker exec: a linha do
// psql (ERROR:  ..., com DETAIL e HINT) ou do mysql (ERROR 1146 (42S02) at
// line 2: ...).
var (
	dbError   = regexp.MustCompile(`(ERROR|FATAL)[: ].*`)
	dbContext = regexp.MustCompile(`^(DETAIL|HINT):`)
	atLine    = regexp.MustCompile(` at line \d+`)
)

// queryError tira do erro do docker exec so a mensagem do banco (sem a
// LINE do psql, que mostraria o cursor que o cais poe em volta).
func queryError(engine string, err error) error {
	var msg []string
	for _, line := range strings.Split(err.Error(), "\n") {
		line = strings.TrimSpace(line)
		if m := dbError.FindString(line); m != "" {
			// o mysql conta as linhas do stdin, com os SET do cais antes
			msg = append(msg, atLine.ReplaceAllString(m, ""))
		} else if len(msg) > 0 && dbContext.MatchString(line) {
			msg = append(msg, line)
		}
	}
	if len(msg) == 0 {
		return err
	}
	return fmt.Errorf("o %s recusou: %s", engine, strings.Join(msg, "\n"))
}

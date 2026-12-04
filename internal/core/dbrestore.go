package core

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/databases"
)

// DumpRestoreRequest pede que um database do cais seja substituido pelo
// conteudo de um arquivo de dump.
type DumpRestoreRequest struct {
	Engine string `json:"engine"` // postgres ou mysql
	Name   string `json:"name"`
}

// DumpRestoreResult diz o que entrou: o formato reconhecido e o tamanho do
// arquivo lido (como veio, comprimido ou nao).
type DumpRestoreResult struct {
	Engine string `json:"engine"`
	Name   string `json:"name"`
	// Format e "custom" (pg_dump -Fc) ou "sql", com " (gzip)" quando veio
	// comprimido.
	Format string `json:"format"`
	Bytes  int64  `json:"bytes"`
}

// DumpRestorer substitui um database pelo dump lido de um arquivo. Fica fora
// da core.API porque o dump e um fluxo de bytes: pelo socket ele vai depois
// do pedido, numa conexao so pra ele, nao como JSON. Fica fora do MCP: o
// arquivo esta com quem roda o comando, nao com a IA.
type DumpRestorer interface {
	RestoreDump(ctx context.Context, req DumpRestoreRequest, dump io.Reader) (DumpRestoreResult, error)
}

var _ DumpRestorer = (*Core)(nil)

// formatos de dump reconhecidos
const (
	dumpSQL    = "sql"
	dumpCustom = "custom"
)

// RestoreDump apaga o database (as conexoes abertas caem), recria com o
// mesmo usuario e senha e restaura o dump: o SQL do pg_dump/mysqldump ou o
// formato custom do pg_dump (-Fc), comprimidos com gzip ou nao. No Postgres
// tudo passa a ser do usuario do app; no MySQL o DEFINER da origem sai.
// O database tem que existir no cais. Se o restore falha, o database fica
// como o restore deixou (vazio no formato custom, que roda numa transacao).
func (c *Core) RestoreDump(ctx context.Context, req DumpRestoreRequest, dump io.Reader) (DumpRestoreResult, error) {
	l := c.deps.Logger.With("acao", "restore_dump", "banco", req.Engine, "database", req.Name)
	began := time.Now()
	res, err := c.restoreDump(ctx, req, dump, l)
	took := time.Since(began).Round(time.Millisecond)
	if err != nil {
		l.Error("restore do dump falhou", "duracao", took, "erro", err)
	} else {
		l.Info("restore do dump terminou", "duracao", took, "formato", res.Format, "bytes", res.Bytes)
	}
	return res, err
}

func (c *Core) restoreDump(ctx context.Context, req DumpRestoreRequest, dump io.Reader, l *slog.Logger) (DumpRestoreResult, error) {
	e, err := databases.Get(req.Engine)
	if err != nil {
		return DumpRestoreResult{}, err
	}
	name := strings.TrimSpace(req.Name)
	if err := databases.CheckIdentifier(name); err != nil {
		return DumpRestoreResult{}, err
	}
	_, pw, err := c.dbCredentials(e.Name, name)
	if err != nil {
		return DumpRestoreResult{}, err
	}
	cfg, err := config.Load(c.deps.ConfigPath)
	if err != nil {
		return DumpRestoreResult{}, err
	}
	if !cfg.HasStack(e.Name) {
		return DumpRestoreResult{}, fmt.Errorf("a stack %s esta desligada: ligue na aba Infra", e.Name)
	}

	// o formato vem do comeco do arquivo, antes de apagar qualquer coisa
	var read atomic.Int64
	in, format, err := sniffDump(countReader{dump, &read})
	if err != nil {
		return DumpRestoreResult{}, err
	}
	if e.Name == databases.MySQL && strings.HasPrefix(format, dumpCustom) {
		return DumpRestoreResult{}, errors.New("o arquivo e um dump do Postgres (formato custom do pg_dump), nao do MySQL")
	}
	var cmd []string
	if strings.HasPrefix(format, dumpCustom) {
		cmd, err = databases.PgRestoreCommand(name)
	} else {
		cmd, err = databases.RestoreCommand(e, name)
	}
	if err != nil {
		return DumpRestoreResult{}, err
	}

	if !c.infra.TryLock() {
		return DumpRestoreResult{}, ErrBusy
	}
	defer c.infra.Unlock()
	defer c.trackImport(e.Name, name, "arquivo ("+format+")", &read)()
	l.Warn("restore do dump comecou: o database sera substituido", "formato", format)

	if err := databases.Drop(ctx, c.deps.ExecInput, e, name); err != nil {
		return DumpRestoreResult{}, err
	}
	if err := databases.Provision(ctx, c.deps.ExecInput, e, name, []byte(pw), nil); err != nil {
		return DumpRestoreResult{}, err
	}
	if e.Name == databases.MySQL {
		sd := databases.StripDefiners(in)
		defer sd.Close()
		in = sd
	}
	if err := c.deps.ExecStream(ctx, e.Container, in, io.Discard, cmd...); err != nil {
		return DumpRestoreResult{}, fmt.Errorf("gravando no database %s: %w%s", name, err, dumpHint(err))
	}
	if e.Name == databases.Postgres {
		sql, err := databases.OwnershipSQL(name)
		if err != nil {
			return DumpRestoreResult{}, err
		}
		if _, err := c.deps.ExecInput(ctx, e.Container, []byte(sql),
			"psql", "-v", "ON_ERROR_STOP=1", "-q", "-U", "postgres", "-d", name); err != nil {
			return DumpRestoreResult{}, fmt.Errorf("passando as tabelas restauradas pro usuario %s: %w", name, err)
		}
	}
	return DumpRestoreResult{Engine: e.Name, Name: name, Format: format, Bytes: read.Load()}, nil
}

// sniffDump le o comeco do dump e diz o formato: gzip e aberto no caminho,
// "PGDMP" e o custom do pg_dump, o resto e SQL. Tar e diretorio do pg_dump
// sao recusados (o pg_restore nao le pelo stdin).
func sniffDump(r io.Reader) (io.Reader, string, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	head, _ := br.Peek(2)
	if len(head) == 0 {
		return nil, "", errors.New("o dump esta vazio: mande o arquivo pela entrada (cais db restore postgres <nome> -yes < arquivo.dump)")
	}
	format, zipped := "", false
	if bytes.Equal(head, []byte{0x1f, 0x8b}) {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return nil, "", fmt.Errorf("o dump parece gzip mas nao abre: %w", err)
		}
		br, zipped = bufio.NewReaderSize(zr, 64*1024), true
	}
	head, err := br.Peek(262)
	if len(head) == 0 {
		if err != nil && err != io.EOF {
			return nil, "", fmt.Errorf("lendo o dump: %w", err)
		}
		return nil, "", errors.New("o dump esta vazio")
	}
	switch {
	case bytes.HasPrefix(head, []byte("PGDMP")):
		format = dumpCustom
	case len(head) >= 262 && string(head[257:262]) == "ustar":
		return nil, "", errors.New("dump no formato tar do pg_dump nao e aceito: gere com pg_dump -Fc (custom) ou em SQL")
	default:
		format = dumpSQL
	}
	if zipped {
		format += " (gzip)"
	}
	return br, format, nil
}

// dumpHint explica os erros mais comuns ao restaurar um arquivo.
func dumpHint(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "unsupported version") && strings.Contains(msg, "file header"):
		return "\n\no dump foi gerado por um pg_dump mais novo que o Postgres do cais: atualize a stack postgres"
	case strings.Contains(msg, "role") && strings.Contains(msg, "does not exist"):
		return "\n\no dump em SQL traz donos e GRANT de usuarios da origem, que nao existem aqui: gere de novo com " +
			"pg_dump --no-owner --no-privileges, ou no formato custom (pg_dump -Fc), que o cais restaura sem dono"
	case strings.Contains(msg, "is not available") && strings.Contains(msg, "extension"):
		return "\n\no Postgres do cais nao tem essa extensao"
	}
	return ""
}

// countReader conta o que passa por ele.
type countReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

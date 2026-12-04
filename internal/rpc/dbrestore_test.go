package rpc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/core/coretest"
)

// restoreAPI e o core falso com o RestoreDump: le o dump inteiro, ou recusa
// sem ler nada quando o database e "nenhum".
type restoreAPI struct {
	*coretest.Recorder
	got  core.DumpRestoreRequest
	dump []byte
}

func (r *restoreAPI) RestoreDump(_ context.Context, req core.DumpRestoreRequest, dump io.Reader) (core.DumpRestoreResult, error) {
	r.got = req
	if req.Name == "nenhum" {
		return core.DumpRestoreResult{}, errors.New("o database postgres/nenhum nao existe no cais")
	}
	b, err := io.ReadAll(dump)
	if err != nil {
		return core.DumpRestoreResult{}, err
	}
	r.dump = b
	return core.DumpRestoreResult{Engine: req.Engine, Name: req.Name, Format: "custom", Bytes: int64(len(b))}, nil
}

// o dump vai depois do pedido, numa conexao so pra ele, e chega inteiro; o
// erro antes de ler volta como erro, sem prender o cliente mandando
func TestRestoreDumpPeloSocket(t *testing.T) {
	api := &restoreAPI{Recorder: coretest.NewRecorder()}
	path := filepath.Join(t.TempDir(), "cais.sock")
	ln, err := Listen(path, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { Serve(ctx, ln, api); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	c, err := Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// maior que os buffers do decoder e do socket, com quebras de linha e
	// algo que parece JSON
	dump := bytes.Repeat([]byte("PGDMP{\"id\":2}\n\x00\xff"), 300_000)
	res, err := c.RestoreDump(ctx, core.DumpRestoreRequest{Engine: "postgres", Name: "loja"}, bytes.NewReader(dump))
	if err != nil {
		t.Fatal(err)
	}
	if api.got != (core.DumpRestoreRequest{Engine: "postgres", Name: "loja"}) || res.Bytes != int64(len(dump)) || res.Format != "custom" {
		t.Errorf("pedido %+v, res %+v", api.got, res)
	}
	if !bytes.Equal(api.dump, dump) {
		t.Errorf("o dump chegou diferente: %d bytes de %d", len(api.dump), len(dump))
	}

	_, err = c.RestoreDump(ctx, core.DumpRestoreRequest{Engine: "postgres", Name: "nenhum"}, bytes.NewReader(dump))
	if err == nil || !strings.Contains(err.Error(), "nao existe no cais") {
		t.Errorf("err = %v", err)
	}
	// a conexao principal continua servindo
	if _, err := c.Snapshot(ctx); err != nil {
		t.Errorf("snapshot depois do restore: %v", err)
	}
}

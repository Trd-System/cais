package mcpserver

import (
	"strings"
	"testing"

	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/core/coretest"
)

// database_query e database_execute chegam no core com o modo certo
func TestConsultaNoBanco(t *testing.T) {
	f := coretest.NewRecorder()
	cs := connectRecorder(t, f)
	v := "pago"
	f.SetOut("QueryDatabase", core.QueryResult{Statement: "SELECT", Columns: []string{"status", "obs"}, Rows: [][]*string{{&v, nil}}})
	out := call(t, cs, "database_query", map[string]any{"engine": "postgres", "database": "loja", "sql": "SELECT status, obs FROM pedidos"}, false)
	if !strings.Contains(out, `"rows":[["pago",null]]`) {
		t.Errorf("query: %s", out)
	}
	call(t, cs, "database_execute", map[string]any{"engine": "postgres", "database": "loja", "sql": "DELETE FROM pedidos WHERE id = 1"}, false)
	calls := f.Take()
	if len(calls) != 2 || calls[0].Args[0].(core.QueryRequest).Write || !calls[1].Args[0].(core.QueryRequest).Write {
		t.Errorf("chamadas: %+v", calls)
	}
}

// as ferramentas de bucket chegam no core com os argumentos
func TestArquivosDoBucket(t *testing.T) {
	f := coretest.NewRecorder()
	cs := connectRecorder(t, f)
	src := "https://chave:segredo@s3.antigo.com.br/site"
	call(t, cs, "bucket_create", map[string]any{"name": "site", "source": src}, false)
	call(t, cs, "bucket_import", map[string]any{"bucket": "site", "source": src}, false)
	call(t, cs, "bucket_export", map[string]any{"bucket": "site", "destination": src}, false)
	call(t, cs, "bucket_objects", map[string]any{"source": src, "path": "img", "recursive": true, "max_items": 10}, false)
	f.SetOut("ReadBucketObject", core.BucketObject{Bucket: "site", Key: "leia.txt", Content: "ola"})
	out := call(t, cs, "bucket_read", map[string]any{"bucket": "site", "key": "leia.txt"}, false)
	if !strings.Contains(out, `"content":"ola"`) {
		t.Errorf("leitura: %s", out)
	}
	calls := f.Take()
	if len(calls) != 5 ||
		calls[0].Args[0] != (core.BucketRequest{Name: "site", Source: src}) ||
		calls[1].Args[0] != (core.BucketImportRequest{Bucket: "site", Source: src}) ||
		calls[2].Args[0] != (core.BucketExportRequest{Bucket: "site", Destination: src}) ||
		calls[3].Args[0] != (core.BucketObjectsRequest{Source: src, Path: "img", Recursive: true, MaxItems: 10}) ||
		calls[4].Args[0] != (core.BucketReadRequest{Bucket: "site", Key: "leia.txt"}) {
		t.Errorf("chamadas: %+v", calls)
	}
}

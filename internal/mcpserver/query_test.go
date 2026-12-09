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

package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/core/coretest"
	"github.com/trdSystemDev/cais/internal/nginx"
)

func connectRecorder(t *testing.T, f *coretest.Recorder) *mcp.ClientSession {
	t.Helper()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := New(f, "teste").Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "teste"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// com o proxy atras do nginx, o deploy diz quais dominios ainda faltam
// publicar; sem o nginx na frente, nada
func TestDeployLembraDoNginx(t *testing.T) {
	f := coretest.NewRecorder()
	cs := connectRecorder(t, f)
	f.SetOut("DeployApp", apps.DeployResult{App: "loja", Commit: "abc"})
	f.SetOut("RollbackApp", apps.DeployResult{App: "loja", Commit: "abc"})
	f.SetOut("PromoteApp", apps.DeployResult{App: "loja", Commit: "abc"})
	f.SetOut("NginxSites", core.NginxSites{BehindProxy: true, Sites: []core.NginxSite{
		{Domain: "loja.exemplo.com", App: "loja", State: nginx.Other},
		{Domain: "api.loja.exemplo.com", App: "loja"},
		{Domain: "blog.exemplo.com", App: "blog", State: nginx.Cais},
		{Domain: "outro.exemplo.com", App: "outro"},
	}})

	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"app_deploy", map[string]any{"app": "loja"}},
		{"app_rollback", map[string]any{"app": "loja"}},
		{"app_promote", map[string]any{"app": "loja-homolog"}},
	} {
		var out deployOut
		json.Unmarshal([]byte(call(t, cs, tc.tool, tc.args, false)), &out)
		if out.Commit != "abc" || len(out.NextSteps) != 2 ||
			!strings.Contains(out.NextSteps[0], "site antigo") || !strings.Contains(out.NextSteps[0], "nginx_publish (domain loja.exemplo.com)") ||
			!strings.Contains(out.NextSteps[1], "nginx_publish (domain api.loja.exemplo.com)") {
			t.Errorf("%s: %+v", tc.tool, out)
		}
	}

	var list appsOut
	json.Unmarshal([]byte(call(t, cs, "apps_list", nil, false)), &list)
	if !list.BehindNginx || len(list.NginxPending) != 3 {
		t.Errorf("apps_list: %+v", list)
	}

	// sem o nginx na frente: nada a fazer
	f.SetOut("NginxSites", core.NginxSites{})
	if out := call(t, cs, "app_deploy", map[string]any{"app": "loja"}, false); strings.Contains(out, "next_steps") {
		t.Errorf("deploy sem nginx: %s", out)
	}
	if out := call(t, cs, "apps_list", nil, false); strings.Contains(out, "nginx") {
		t.Errorf("apps_list sem nginx: %s", out)
	}
}

package mcpserver

import (
	"context"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/nginx"
)

// Com o proxy do cais atras do nginx da VPS, o deploy nao basta: o dominio
// so chega no app depois do nginx_publish. A IA esquecia esse passo, entao
// as respostas do deploy, da promocao, do rollback e do apps_list dizem o
// que falta, dominio por dominio.

// deployOut e a resposta do app_deploy, app_promote e app_rollback.
type deployOut struct {
	apps.DeployResult
	// NextSteps e o que falta pro app atender de fato (o nginx_publish
	// dos dominios que o nginx ainda nao repassa pro cais).
	NextSteps []string `json:"next_steps,omitempty"`
}

// appsOut e a resposta do apps_list.
type appsOut struct {
	core.Apps
	// BehindNginx: o proxy do cais esta atras do nginx da VPS; o dominio de
	// um app so chega nele com o nginx_publish.
	BehindNginx bool `json:"behind_nginx,omitempty"`
	// NginxPending sao os dominios dos apps que o nginx ainda nao repassa
	// pro cais, cada um com o passo que falta.
	NginxPending []string `json:"nginx_pending,omitempty"`
}

// nginxPending diz, com o proxy atras do nginx, cada dominio (do app, ou de
// todos com app vazio) que o nginx ainda nao repassa pro cais e o que
// fazer. Sem o nginx na frente, ou se a leitura falha, nada.
func (t tools) nginxPending(ctx context.Context, app string) (behind bool, steps []string) {
	sites, err := t.api.NginxSites(ctx)
	if err != nil || !sites.BehindProxy {
		return false, nil
	}
	for _, s := range sites.Sites {
		if s.State == nginx.Cais || (app != "" && s.App != app) {
			continue
		}
		who := s.App
		if who == "" {
			who = "S3 do Garage"
		}
		switch s.State {
		case nginx.Other:
			steps = append(steps, s.Domain+" ("+who+"): o nginx da VPS ainda manda pro site antigo, entao quem responde e o app antigo, nao o do cais. "+
				"Falta nginx_publish (domain "+s.Domain+") depois da importacao dos dados; se nao sabe se os dados ja vieram, pergunte ao usuario antes.")
		default:
			steps = append(steps, s.Domain+" ("+who+"): nenhum site do nginx da VPS atende o dominio, entao ele nao chega no app. "+
				"Falta nginx_publish (domain "+s.Domain+").")
		}
	}
	return true, steps
}

// withNginx junta o que falta no nginx a resposta de um deploy que deu certo.
func (t tools) withNginx(ctx context.Context, res apps.DeployResult, err error) (deployOut, error) {
	out := deployOut{DeployResult: res}
	if err == nil && res.App != "" {
		_, out.NextSteps = t.nginxPending(ctx, res.App)
	}
	return out, err
}

// nextStepsHelp vai na descricao das ferramentas que fazem deploy.
const nextStepsHelp = "next_steps, quando vem, e o que ainda falta pro app atender (ex: nginx_publish do dominio, com o proxy do cais atras do nginx da VPS): faca antes de dar o deploy por concluido."

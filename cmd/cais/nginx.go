package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
)

// runNginx lista os dominios do cais no nginx da VPS e publica um deles
// (migracao com o proxy do cais atras do nginx).
func (e *cli) runNginx(args []string) error {
	sub, args := subcommand(args)
	fs, socket := e.newFlags("nginx " + sub)
	pos, err := e.parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if sub != "list" && sub != "publish" {
		return groupError("nginx", sub)
	}
	if sub == "publish" && len(pos) != 1 {
		return errors.New("uso: cais nginx publish <dominio>")
	}
	c, err := e.connect(*socket)
	if err != nil {
		return err
	}
	defer c.Close()
	ctx := context.Background()

	if sub == "list" {
		sites, err := c.NginxSites(ctx)
		if err != nil {
			return err
		}
		if !sites.BehindProxy {
			fmt.Fprintln(e.out, "O proxy do cais nao esta atras de outro: o Traefik atende os dominios direto.")
		}
		if len(sites.Sites) == 0 {
			fmt.Fprintln(e.out, "Nenhum dominio de app no ar.")
			return nil
		}
		w := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "DOMINIO\tAPP\tNO NGINX")
		for _, s := range sites.Sites {
			app := s.App
			if app == "" {
				app = "(S3)"
			}
			state := map[string]string{"cais": "cais", "outro": "site antigo", "": "sem site"}[string(s.State)]
			if len(s.Others) > 0 {
				state += " (tambem em " + strings.Join(s.Others, ", ") + ")"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", s.Domain, app, state)
		}
		return w.Flush()
	}

	fmt.Fprintf(e.out, "Publicando %s no nginx (site, certificado e reload)...\n", pos[0])
	res, err := c.PublishNginx(ctx, pos[0])
	if res.Backup != "" {
		fmt.Fprintf(e.out, "site antigo guardado em %s\n", res.Backup)
	}
	if err != nil {
		return err
	}
	if res.NewCert {
		fmt.Fprintln(e.out, "certificado do nginx emitido (certbot)")
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(e.out, "aviso: "+w)
	}
	if res.ProbeError != "" {
		fmt.Fprintf(e.out, "%s publicado, mas o teste falhou: %s\n", res.Domain, res.ProbeError)
		return nil
	}
	fmt.Fprintf(e.out, "%s publicado: https://%s/ -> %d\n", res.Domain, res.Domain, res.Status)
	return nil
}

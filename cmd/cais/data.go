package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"text/tabwriter"
	"time"

	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/databases"
	"github.com/trdSystemDev/cais/internal/ptyio"
)

// runBucket cria, lista, exclui e importa buckets no Garage da infra, e
// le os arquivos de um bucket do cais ou de outro S3.
func (e *cli) runBucket(args []string) error {
	sub, args := subcommand(args)
	fs, socket := e.newFlags("bucket " + sub)
	yes := fs.Bool("yes", false, "delete: nao pede confirmacao")
	imp := fs.Bool("import", false, "create: copia os arquivos de um bucket de outro S3 (pede o endereco)")
	fromSource := fs.Bool("source", false, "ls, cat: le um bucket de outro S3 em vez de um do cais (pede o endereco)")
	recursive := fs.Bool("r", false, "ls: todos os arquivos abaixo da pasta")
	limit := fs.Int("n", 0, "ls: maximo de itens (padrao 100, ate 1000)")
	maxBytes := fs.Int64("max", 0, "cat: maximo lido do comeco do arquivo, em bytes (padrao 65536, ate 524288)")
	pos, err := e.parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	switch sub {
	case "create", "list", "delete", "import", "export", "ls", "cat":
	default:
		return groupError("bucket", sub)
	}
	switch {
	case sub == "import" && len(pos) != 1:
		return errors.New("uso: cais bucket import <bucket>")
	case sub == "export" && len(pos) != 1:
		return errors.New("uso: cais bucket export <bucket>")
	case sub == "ls" && (*fromSource && len(pos) > 1 || !*fromSource && (len(pos) < 1 || len(pos) > 2)):
		return errors.New("uso: cais bucket ls <bucket> [pasta] [-r] [-n N]  (ou: cais bucket ls -source [pasta])")
	case sub == "cat" && (*fromSource && len(pos) != 1 || !*fromSource && len(pos) != 2):
		return errors.New("uso: cais bucket cat <bucket> <arquivo> [-max N]  (ou: cais bucket cat -source <arquivo>)")
	}
	// o endereco tem o segredo da origem: nunca por argumento
	var source string
	if sub == "export" {
		if source, err = e.readSecret("Bucket de destino (https://chave:segredo@host:porta/bucket?region=...): "); err != nil {
			return err
		}
		if source == "" {
			return errors.New("endereco de destino vazio")
		}
	}
	if sub == "import" || *fromSource && (sub == "ls" || sub == "cat") {
		if source, err = e.readSecret("Bucket de origem (https://chave:segredo@host:porta/bucket): "); err != nil {
			return err
		}
		if source == "" {
			return errors.New("endereco de origem vazio")
		}
	}
	c, err := e.connect(*socket)
	if err != nil {
		return err
	}
	defer c.Close()
	ctx := context.Background()

	switch sub {
	case "create":
		if len(pos) != 1 {
			return errors.New("uso: cais bucket create <nome> [-import]")
		}
		req := core.BucketRequest{Name: pos[0]}
		var info core.BucketInfo
		if *imp {
			// o endereco tem o segredo da origem: nunca por argumento
			if req.Source, err = e.readSecret("Bucket de origem (https://chave:segredo@host:porta/bucket): "); err != nil {
				return err
			}
			if req.Source == "" {
				return errors.New("endereco de origem vazio")
			}
			info, err = e.createBucketImporting(ctx, c, req)
		} else {
			info, err = c.CreateBucket(ctx, req)
		}
		if err != nil {
			return err
		}
		if info.Imported != "" {
			fmt.Fprintf(e.out, "Bucket %s criado com os arquivos de %s (%d arquivos, %s).\n", info.Name, info.Imported, info.ImportedFiles, databases.HumanSize(info.ImportedBytes))
		} else {
			fmt.Fprintf(e.out, "Bucket %s criado (endpoint %s, regiao %s, path-style, rede %s).\n", info.Name, info.Endpoint, info.Region, info.Network)
		}
		fmt.Fprintf(e.out, "Ligue ao app com: cais app bucket <app> %s (o app recebe as variaveis %s).\n", info.Name, strings.Join(info.Vars, ", "))
	case "delete":
		if len(pos) != 1 {
			return errors.New("uso: cais bucket delete <nome> [-yes]")
		}
		if err := e.confirmName(*yes, pos[0], "Excluir o bucket "+pos[0]+" apaga o bucket e a chave dele (o Garage so exclui bucket vazio). Nao tem volta."); err != nil {
			return err
		}
		if err := c.DeleteBucket(ctx, pos[0]); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "Bucket %s excluido.\n", pos[0])
	case "import":
		res, err := importingBucket(ctx, e, c, pos[0], func() (core.BucketImport, error) {
			return c.ImportBucket(ctx, core.BucketImportRequest{Bucket: pos[0], Source: source})
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.out, "%d arquivos (%s) copiados de %s pro bucket %s.\n", res.Files, databases.HumanSize(res.Bytes), res.Source, res.Bucket)
	case "export":
		res, err := importingBucket(ctx, e, c, pos[0], func() (core.BucketExport, error) {
			return c.ExportBucket(ctx, core.BucketExportRequest{Bucket: pos[0], Destination: source})
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.out, "%d arquivos (%s) copiados do bucket %s pra %s.\n", res.Files, databases.HumanSize(res.Bytes), res.Bucket, res.Destination)
	case "ls":
		req := core.BucketObjectsRequest{Source: source, Recursive: *recursive, MaxItems: *limit}
		if *fromSource {
			pos = append([]string{""}, pos...)
		}
		req.Bucket = pos[0]
		if len(pos) > 1 {
			req.Path = pos[1]
		}
		res, err := c.BucketObjects(ctx, req)
		if err != nil {
			return err
		}
		e.printObjects(res)
	case "cat":
		req := core.BucketReadRequest{Source: source, MaxBytes: *maxBytes}
		if *fromSource {
			req.Key = pos[0]
		} else {
			req.Bucket, req.Key = pos[0], pos[1]
		}
		obj, err := c.ReadBucketObject(ctx, req)
		if err != nil {
			return err
		}
		if obj.Binary {
			fmt.Fprintf(e.out, "%s nao e texto (%s, %s): nao mostro.\n", obj.Key, cmpOr(obj.MimeType, "tipo desconhecido"), databases.HumanSize(obj.Size))
			return nil
		}
		fmt.Fprint(e.out, obj.Content)
		if obj.Truncated {
			fmt.Fprintf(e.err, "\n(so os primeiros %s de %s: aumente com -max)\n", databases.HumanSize(int64(len(obj.Content))), databases.HumanSize(obj.Size))
		}
	case "list":
		list, err := c.Buckets(ctx)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(e.out, "Nenhum bucket criado pelo cais. Crie com: cais bucket create <nome>")
			return nil
		}
		w := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "BUCKET\tSECRETS\tESPACO\tAPP")
		for _, b := range list {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", b.Name, strings.Join(b.Vars, ", "), cmpOr(b.Size, "?"), cmpOr(strings.Join(b.Apps, ", "), "-"))
		}
		w.Flush()
	}
	return nil
}

// runDB cria e lista bancos na infra.
func (e *cli) runDB(args []string) error {
	sub, args := subcommand(args)
	fs, socket := e.newFlags("db " + sub)
	exts := fs.String("extensions", "", "extensoes do Postgres, separadas por virgula (ex: postgis)")
	yes := fs.Bool("yes", false, "delete: nao pede confirmacao; restore: confirma que o database sera substituido")
	imp := fs.Bool("import", false, "create: importa de outro servidor (pede a string de conexao)")
	pos, err := e.parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if sub != "create" && sub != "list" && sub != "credentials" && sub != "console" && sub != "delete" && sub != "restore" {
		return groupError("db", sub)
	}
	// a string de conexao tem a senha da origem: nunca por argumento
	var source string
	if sub == "create" && *imp {
		var err error
		if source, err = e.readSecret("String de conexao do banco de origem: "); err != nil {
			return err
		}
		if source == "" {
			return errors.New("string de conexao vazia")
		}
	}
	c, err := e.connect(*socket)
	if err != nil {
		return err
	}
	defer c.Close()
	ctx := context.Background()

	switch sub {
	case "console":
		if len(pos) < 1 || len(pos) > 2 {
			return errors.New("uso: cais db console postgres|mysql [database]")
		}
		var db string
		if len(pos) == 2 {
			db = pos[1]
		}
		return e.openTerminal(ctx, c, core.ShellRequest{Engine: pos[0], Database: db}, map[string]string{"postgres": "psql", "mysql": "mysql"}[pos[0]],
			"ssh -t cais@vps db console "+pos[0])
	case "create":
		if len(pos) != 2 {
			return errors.New("uso: cais db create postgres|mysql <nome> [-extensions postgis] [-import]")
		}
		req := core.DatabaseRequest{Engine: pos[0], Name: pos[1], Extensions: splitList(*exts), Source: source}
		var info core.DatabaseInfo
		if source == "" {
			info, err = c.CreateDatabase(ctx, req)
		} else {
			info, err = e.createImporting(ctx, c, req)
		}
		if err != nil {
			return err
		}
		if info.Imported != "" {
			fmt.Fprintf(e.out, "Database %s criado no %s com o conteudo de %s (dump de %s).\n", info.Name, info.Engine, info.Imported, databases.HumanSize(info.ImportedBytes))
		} else {
			fmt.Fprintf(e.out, "Database %s criado no %s (host %s:%d, rede %s).\n", info.Name, info.Engine, info.Host, info.Port, info.Network)
		}
		fmt.Fprintf(e.out, "Ligue ao app com: cais app db <app> %s/%s (o app recebe as variaveis %s).\n", info.Engine, info.Name, strings.Join(info.Vars, ", "))
	case "credentials":
		if len(pos) != 2 {
			return errors.New("uso: cais db credentials postgres|mysql <nome>")
		}
		d, err := c.DatabaseCredentials(ctx, pos[0], pos[1])
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
		fmt.Fprintf(w, "Host\t%s\nPorta\t%d\nDatabase\t%s\nUsuario\t%s\nSenha\t%s\nURL\t%s\n", d.Host, d.Port, d.Database, d.User, d.Password, d.URL)
		w.Flush()
		fmt.Fprintf(e.out, "\nDo seu computador, abra o tunel antes (com o seu usuario da VPS: o usuario cais nao abre tunel):\n  %s\n", d.Tunnel)
	case "restore":
		return e.restoreDump(ctx, c, pos, *yes)
	case "delete":
		if len(pos) != 2 {
			return errors.New("uso: cais db delete postgres|mysql <nome> [-yes]")
		}
		if err := e.confirmName(*yes, pos[1], "Excluir o database "+pos[0]+"/"+pos[1]+" apaga todos os dados dele e o usuario. Nao tem volta."); err != nil {
			return err
		}
		if err := c.DeleteDatabase(ctx, pos[0], pos[1]); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "Database %s/%s excluido.\n", pos[0], pos[1])
	case "list":
		list, err := c.Databases(ctx)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(e.out, "Nenhum database criado pelo cais. Crie com: cais db create postgres <nome>")
		}
		w := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "DATABASE\tSECRETS\tESPACO\tAPP")
		for _, d := range list {
			fmt.Fprintf(w, "%s/%s\t%s\t%s\t%s\n", d.Engine, d.Name, strings.Join(d.Vars, ", "), dbSize(d), cmpOr(strings.Join(d.Apps, ", "), "-"))
		}
		w.Flush()
	}
	return nil
}

// createImporting cria o database importando de outro servidor e mostra o
// andamento (quanto do dump ja foi copiado) enquanto espera.
func (e *cli) createImporting(ctx context.Context, c daemonAPI, req core.DatabaseRequest) (core.DatabaseInfo, error) {
	states, unsubscribe, err := c.Subscribe(ctx)
	if err != nil {
		return core.DatabaseInfo{}, err
	}
	printed := make(chan struct{})
	go func() {
		defer close(printed)
		var shown int64 = -1
		var last time.Time
		for st := range states {
			im := st.Import
			if im == nil || im.Engine != req.Engine || im.Name != req.Name {
				continue
			}
			if shown < 0 {
				fmt.Fprintf(e.out, "Importando de %s...\n", im.Source)
				shown = 0
			}
			if im.Bytes > shown && time.Since(last) >= 3*time.Second {
				fmt.Fprintf(e.out, "  %s copiados\n", databases.HumanSize(im.Bytes))
				shown, last = im.Bytes, time.Now()
			}
		}
	}()
	info, err := c.CreateDatabase(ctx, req)
	unsubscribe()
	<-printed
	return info, err
}

// restoreDump e o cais db restore: o dump vem pela entrada (o arquivo, ou o
// ssh de quem roda cais -r) e vai pro daemon enquanto e lido. A entrada e o
// arquivo, entao nao da pra perguntar: confirma com -yes.
func (e *cli) restoreDump(ctx context.Context, c daemonAPI, pos []string, yes bool) error {
	const usage = "uso: cais db restore postgres|mysql <nome> -yes < arquivo.dump"
	if len(pos) != 2 {
		return errors.New(usage)
	}
	if ptyio.IsTerminal(e.in) {
		return errors.New("mande o dump pela entrada, " + usage)
	}
	if !yes {
		return fmt.Errorf("restaurar substitui todo o conteudo do database %s/%s (as conexoes abertas caem) e nao tem volta: confirme com -yes\n%s", pos[0], pos[1], usage)
	}
	restorer, ok := c.(core.DumpRestorer)
	if !ok {
		return errors.New("este cliente nao restaura dump")
	}
	var sent atomic.Int64
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(3 * time.Second)
		defer t.Stop()
		var shown int64
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if n := sent.Load(); n > shown {
					fmt.Fprintf(e.out, "  %s enviados\n", databases.HumanSize(n))
					shown = n
				}
			}
		}
	}()
	fmt.Fprintf(e.out, "Restaurando o dump no database %s/%s...\n", pos[0], pos[1])
	res, err := restorer.RestoreDump(ctx, core.DumpRestoreRequest{Engine: pos[0], Name: pos[1]}, countingReader{e.in, &sent})
	close(done)
	if err != nil {
		return err
	}
	fmt.Fprintf(e.out, "Database %s/%s restaurado do dump (%s, %s).\n", res.Engine, res.Name, res.Format, databases.HumanSize(res.Bytes))
	return nil
}

// countingReader conta o que ja foi lido.
type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// dbSize e o espaco ocupado, ou ? se a instancia nao respondeu.
func dbSize(d core.DatabaseInfo) string {
	if d.Size == nil {
		return "?"
	}
	return databases.HumanSize(*d.Size)
}

// printObjects mostra a listagem de uma pasta do bucket.
func (e *cli) printObjects(res core.BucketObjects) {
	if len(res.Objects) == 0 {
		fmt.Fprintf(e.out, "Nada em %s/%s.\n", res.Bucket, res.Path)
		return
	}
	w := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TAMANHO\tMODIFICADO\tARQUIVO")
	for _, o := range res.Objects {
		if o.Dir {
			fmt.Fprintf(w, "-\t-\t%s\n", o.Key)
			continue
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", databases.HumanSize(o.Size), o.Modified.Local().Format("2006-01-02 15:04"), o.Key)
	}
	w.Flush()
	if res.Truncated {
		fmt.Fprintf(e.err, "(ha mais: entre numa pasta ou aumente com -n)\n")
	}
}

// createBucketImporting cria o bucket copiando de outro S3 e mostra o
// andamento (arquivos e bytes copiados) enquanto espera.
func (e *cli) createBucketImporting(ctx context.Context, c daemonAPI, req core.BucketRequest) (core.BucketInfo, error) {
	return importingBucket(ctx, e, c, req.Name, func() (core.BucketInfo, error) { return c.CreateBucket(ctx, req) })
}

// importingBucket roda a copia pro bucket name e mostra o andamento
// (arquivos e bytes copiados) enquanto espera.
func importingBucket[T any](ctx context.Context, e *cli, c daemonAPI, name string, run func() (T, error)) (T, error) {
	var zero T
	states, unsubscribe, err := c.Subscribe(ctx)
	if err != nil {
		return zero, err
	}
	printed := make(chan struct{})
	go func() {
		defer close(printed)
		var shown int64 = -1
		var last time.Time
		for st := range states {
			im := st.Import
			if im == nil || im.Engine != "garage" || im.Name != name {
				continue
			}
			if shown < 0 {
				if im.Export {
					fmt.Fprintf(e.out, "Copiando pra %s...\n", im.Source)
				} else {
					fmt.Fprintf(e.out, "Copiando de %s...\n", im.Source)
				}
				shown = 0
			}
			if im.Bytes > shown && time.Since(last) >= 3*time.Second {
				fmt.Fprintf(e.out, "  %d arquivos, %s copiados\n", im.Files, databases.HumanSize(im.Bytes))
				shown, last = im.Bytes, time.Now()
			}
		}
	}()
	res, err := run()
	unsubscribe()
	<-printed
	return res, err
}

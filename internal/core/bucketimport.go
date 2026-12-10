package core

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/trdSystemDev/cais/internal/buckets"
	"github.com/trdSystemDev/cais/internal/docker"
)

// importBucket copia todos os arquivos do bucket de origem pro bucket name
// do Garage (com a chave key). Devolve os arquivos e os bytes copiados.
func (c *Core) importBucket(ctx context.Context, name string, key buckets.Key, src buckets.Source) (int64, int64, error) {
	return c.copyBucket(ctx, name, key, src, false)
}

// copyBucket copia entre o bucket name do Garage (com a chave key) e o de
// outro S3 (remote): dele pro Garage, ou com export do Garage pra ele. Um
// container de uma vez com o rclone, na rede do Garage e, se remote e um
// container desta VPS (pelo nome), nas redes dele. Devolve os arquivos e os
// bytes copiados.
func (c *Core) copyBucket(ctx context.Context, name string, key buckets.Key, remote buckets.Source, export bool) (int64, int64, error) {
	opts, err := c.rcloneOptions(ctx, &remote)
	if err != nil {
		return 0, 0, err
	}
	src := remote

	var files, bytes atomic.Int64
	c.update(func(s *State) {
		s.Import = &DBImport{Engine: "garage", Name: name, Source: src.String(), Export: export, StartedAt: c.deps.Now()}
	})
	defer c.update(func(s *State) { s.Import = nil })
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(importProgress)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				f, n := files.Load(), bytes.Load()
				c.update(func(s *State) {
					if s.Import != nil {
						im := *s.Import
						im.Files, im.Bytes = f, n
						s.Import = &im
					}
				})
			}
		}
	}()

	// o log do rclone (JSON, uma linha por evento): o andamento e os erros
	pr, pw := io.Pipe()
	var errs []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			l, ok := buckets.ParseCopyLog(sc.Text())
			switch {
			case !ok:
				if t := strings.TrimSpace(sc.Text()); t != "" {
					errs = appendTail(errs, t)
				}
			case l.Stats != nil:
				files.Store(l.Stats.Transfers)
				bytes.Store(l.Stats.Bytes)
			case l.Level == "error" || l.Level == "critical":
				errs = appendTail(errs, l.Msg)
			}
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	remoteKeys, garageKeys := src.AccessKey+"\n"+src.SecretKey+"\n", key.ID+"\n"+key.Secret+"\n"
	stdin, cmd := remoteKeys+garageKeys, buckets.CopyCommand(src.Target(), buckets.GarageTarget(name))
	if export {
		stdin, cmd = garageKeys+remoteKeys, buckets.CopyCommand(buckets.GarageTarget(name), src.Target())
	}
	err = c.deps.RunContainer(ctx, opts, strings.NewReader(stdin), pw, cmd...)
	pw.Close()
	<-done
	if err != nil {
		msg := err.Error()
		if len(errs) > 0 {
			msg = strings.Join(errs, "\n")
		}
		if export {
			return 0, 0, fmt.Errorf("copiando pra %s: %s%s", src, msg, bucketDestinationHint(msg))
		}
		return 0, 0, fmt.Errorf("copiando de %s: %s%s", src, msg, bucketSourceHint(msg))
	}
	return files.Load(), bytes.Load(), nil
}

// rcloneOptions e o container do rclone: na rede do Garage e, se src e um
// container desta VPS (pelo nome), nas redes dele.
func (c *Core) rcloneOptions(ctx context.Context, src *buckets.Source) (docker.RunOptions, error) {
	opts := docker.RunOptions{Image: buckets.CopyImage, Entrypoint: "sh", Networks: []string{buckets.Network}}
	if src == nil || !buckets.SourceIsLocalName(src.Host) {
		return opts, nil
	}
	nets, ok := c.deps.ContainerNetworks(ctx, src.Host)
	if !ok {
		return opts, fmt.Errorf("nao achei o container %s nesta VPS: use o nome de um container que esta rodando ou o endereco publico da origem", src.Host)
	}
	for _, n := range nets {
		if !slices.Contains(opts.Networks, n) && n != "host" && n != "none" {
			opts.Networks = append(opts.Networks, n)
		}
	}
	return opts, nil
}

// dropImportedBucket apaga o bucket de uma importacao que falhou: os
// arquivos ja copiados (o Garage so exclui bucket vazio), o bucket e a
// chave.
func (c *Core) dropImportedBucket(ctx context.Context, name string, key buckets.Key) error {
	opts := docker.RunOptions{Image: buckets.CopyImage, Entrypoint: "sh", Networks: []string{buckets.Network}}
	stdin := strings.NewReader(key.ID + "\n" + key.Secret + "\n")
	if err := c.deps.RunContainer(ctx, opts, stdin, io.Discard, buckets.CleanCommand(name)...); err != nil {
		return err
	}
	return buckets.Delete(ctx, c.deps.Exec, name, key.ID)
}

// appendTail guarda as ultimas mensagens de erro (as primeiras costumam
// ser so o rclone tentando de novo).
func appendTail(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	list = append(list, s)
	if len(list) > 5 {
		list = list[len(list)-5:]
	}
	return list
}

// bucketSourceHint explica os erros mais comuns ao ler a origem.
func bucketSourceHint(msg string) string {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "invalidaccesskeyid") || strings.Contains(m, "signaturedoesnotmatch") || strings.Contains(m, "accessdenied") || strings.Contains(m, "403"):
		return "\n\nchave ou segredo da origem recusados (ou sem permissao de leitura no bucket)"
	case strings.Contains(m, "authorizationheadermalformed") || strings.Contains(m, "region"):
		return "\n\na origem usa outra regiao: informe no fim do endereco, ex: ?region=sa-east-1"
	case strings.Contains(m, "nosuchbucket") || strings.Contains(m, "directory not found"):
		return "\n\no bucket nao existe na origem: confira o nome no fim do endereco"
	case strings.Contains(m, "no such host") || strings.Contains(m, "connection refused") || strings.Contains(m, "timeout"):
		return "\n\nnao alcancei a origem: confira o endereco (container desta VPS: o nome dele e a porta interna, ex: http://minio:9000)"
	}
	return ""
}

// bucketDestinationHint explica os erros mais comuns ao gravar no destino
// de uma exportacao.
func bucketDestinationHint(msg string) string {
	m := strings.ToLower(msg)
	switch {
	case strings.Contains(m, "invalidaccesskeyid") || strings.Contains(m, "signaturedoesnotmatch") || strings.Contains(m, "accessdenied") || strings.Contains(m, "403"):
		return "\n\nchave ou segredo do destino recusados (ou sem permissao de escrita no bucket)"
	case strings.Contains(m, "authorizationheadermalformed") || strings.Contains(m, "region"):
		return "\n\no destino usa outra regiao: informe no fim do endereco, ex: ?region=auto (R2)"
	case strings.Contains(m, "nosuchbucket"):
		return "\n\no bucket nao existe no destino: crie no painel do provedor (a exportacao nao cria bucket) e confira o nome no fim do endereco"
	case strings.Contains(m, "no such host") || strings.Contains(m, "connection refused") || strings.Contains(m, "timeout"):
		return "\n\nnao alcancei o destino: confira o endereco (R2: https://<account_id>.r2.cloudflarestorage.com/<bucket>?region=auto)"
	}
	return ""
}

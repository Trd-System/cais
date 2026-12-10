package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/trdSystemDev/cais/internal/buckets"
	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/docker"
)

// BucketImportRequest pede a copia dos arquivos de um bucket de outro S3
// pra um bucket do cais que ja existe.
type BucketImportRequest struct {
	// Bucket e o bucket do cais que recebe os arquivos.
	Bucket string `json:"bucket"`
	// Source e o bucket de origem (https://chave:segredo@host:porta/bucket).
	// Tem o segredo: nunca vai pra log nem pro estado.
	Source string `json:"source"`
}

// BucketImport e o resultado de uma importacao: a origem sem o segredo e o
// que foi copiado.
type BucketImport struct {
	Bucket string `json:"bucket"`
	Source string `json:"source"`
	Files  int64  `json:"files"`
	Bytes  int64  `json:"bytes"`
}

// BucketExportRequest pede a copia dos arquivos de um bucket do cais pra
// um bucket de outro S3 (ex: o R2).
type BucketExportRequest struct {
	// Bucket e o bucket do cais de onde os arquivos saem.
	Bucket string `json:"bucket"`
	// Destination e o bucket de destino, ja criado
	// (https://chave:segredo@host:porta/bucket?region=...). Tem o segredo:
	// nunca vai pra log nem pro estado.
	Destination string `json:"destination"`
}

// BucketExport e o resultado de uma exportacao: o destino sem o segredo e
// o que foi copiado.
type BucketExport struct {
	Bucket      string `json:"bucket"`
	Destination string `json:"destination"`
	Files       int64  `json:"files"`
	Bytes       int64  `json:"bytes"`
}

// BucketObjectsRequest pede os arquivos de uma pasta de um bucket do cais
// (Bucket) ou de outro S3 (Source, como na importacao).
type BucketObjectsRequest struct {
	Bucket string `json:"bucket,omitempty"`
	Source string `json:"source,omitempty"`
	// Path e a pasta dentro do bucket (vazio: a raiz).
	Path string `json:"path,omitempty"`
	// Recursive lista todos os arquivos abaixo da pasta; sem ele, so os
	// dela e as subpastas.
	Recursive bool `json:"recursive,omitempty"`
	// MaxItems e o maximo devolvido (0: 100; ate 1000).
	MaxItems int `json:"max_items,omitempty"`
}

// BucketObjects e a listagem de uma pasta.
type BucketObjects struct {
	// Bucket e o nome do bucket do cais, ou a origem sem o segredo.
	Bucket  string           `json:"bucket"`
	Path    string           `json:"path,omitempty"`
	Objects []buckets.Object `json:"objects"`
	// Truncated: havia mais que MaxItems (use path ou um max_items maior).
	Truncated bool `json:"truncated,omitempty"`
}

// BucketReadRequest pede o conteudo de um arquivo de um bucket do cais
// (Bucket) ou de outro S3 (Source).
type BucketReadRequest struct {
	Bucket string `json:"bucket,omitempty"`
	Source string `json:"source,omitempty"`
	Key    string `json:"key"`
	// MaxBytes e o maximo lido do comeco do arquivo (0: 64 KiB; ate 512 KiB).
	MaxBytes int64 `json:"max_bytes,omitempty"`
}

// BucketObject e um arquivo lido: o conteudo so se for texto.
type BucketObject struct {
	Bucket   string    `json:"bucket"`
	Key      string    `json:"key"`
	Size     int64     `json:"size"`
	MimeType string    `json:"mime_type,omitempty"`
	Modified time.Time `json:"modified,omitzero"`
	// Binary: o arquivo nao e texto (UTF-8) e Content fica vazio.
	Binary  bool   `json:"binary,omitempty"`
	Content string `json:"content,omitempty"`
	// Truncated: Content e so o comeco do arquivo (MaxBytes).
	Truncated bool `json:"truncated,omitempty"`
}

const (
	defaultBucketItems = 100
	maxBucketItems     = 1000
	defaultBucketRead  = 64 << 10
	maxBucketRead      = 512 << 10
	// bucketReadTimeout cobre o container do rclone subir e a listagem
	bucketReadTimeout = 2 * time.Minute
)

// ImportBucket copia os arquivos da origem pro bucket do cais. Os que ja
// estao no bucket ficam; um com o mesmo nome e trocado pelo da origem
// (quando muda). Se a copia falha no meio, o que ja veio fica: repetir copia
// so o que falta.
func (c *Core) ImportBucket(ctx context.Context, req BucketImportRequest) (BucketImport, error) {
	name := strings.TrimSpace(req.Bucket)
	if err := buckets.CheckName(name); err != nil {
		return BucketImport{}, err
	}
	if strings.TrimSpace(req.Source) == "" {
		return BucketImport{}, errors.New("falta a origem: https://chave:segredo@host:porta/bucket")
	}
	src, err := buckets.ParseSource(req.Source)
	if err != nil {
		return BucketImport{}, err
	}
	if err := c.garageOn(); err != nil {
		return BucketImport{}, err
	}
	id, secret, err := c.bucketCredentials(name)
	if err != nil {
		return BucketImport{}, err
	}
	if !c.infra.TryLock() {
		return BucketImport{}, ErrBusy
	}
	defer c.infra.Unlock()
	l := c.deps.Logger.With("acao", "importacao-bucket", "bucket", name, "origem", src.String())
	l.Info("importando arquivos")
	files, n, err := c.importBucket(ctx, name, buckets.Key{ID: id, Secret: secret}, src)
	if err != nil {
		l.Warn("importacao falhou", "erro", err)
		return BucketImport{}, err
	}
	l.Info("importacao concluida", "arquivos", files, "bytes", n)
	return BucketImport{Bucket: name, Source: src.String(), Files: files, Bytes: n}, nil
}

// ExportBucket copia os arquivos do bucket do cais pro destino. O bucket do
// cais so e lido. No destino, nada e apagado; um arquivo com o mesmo
// caminho e trocado (quando muda). Se a copia falha no meio, o que ja foi
// fica: repetir copia so o que falta.
func (c *Core) ExportBucket(ctx context.Context, req BucketExportRequest) (BucketExport, error) {
	name := strings.TrimSpace(req.Bucket)
	if err := buckets.CheckName(name); err != nil {
		return BucketExport{}, err
	}
	if strings.TrimSpace(req.Destination) == "" {
		return BucketExport{}, errors.New("falta o destino: https://chave:segredo@host:porta/bucket")
	}
	dst, err := buckets.ParseDestination(req.Destination)
	if err != nil {
		return BucketExport{}, err
	}
	if dst.Endpoint == buckets.Endpoint {
		return BucketExport{}, errors.New("o destino e o proprio Garage do cais: pra copiar entre buckets do cais, use o import no bucket de destino")
	}
	if err := c.garageOn(); err != nil {
		return BucketExport{}, err
	}
	id, secret, err := c.bucketCredentials(name)
	if err != nil {
		return BucketExport{}, err
	}
	if !c.infra.TryLock() {
		return BucketExport{}, ErrBusy
	}
	defer c.infra.Unlock()
	l := c.deps.Logger.With("acao", "exportacao-bucket", "bucket", name, "destino", dst.String())
	l.Info("exportando arquivos")
	files, n, err := c.copyBucket(ctx, name, buckets.Key{ID: id, Secret: secret}, dst, true)
	if err != nil {
		l.Warn("exportacao falhou", "erro", err)
		return BucketExport{}, err
	}
	l.Info("exportacao concluida", "arquivos", files, "bytes", n)
	return BucketExport{Bucket: name, Destination: dst.String(), Files: files, Bytes: n}, nil
}

// BucketObjects lista uma pasta do bucket.
func (c *Core) BucketObjects(ctx context.Context, req BucketObjectsRequest) (BucketObjects, error) {
	switch {
	case req.MaxItems == 0:
		req.MaxItems = defaultBucketItems
	case req.MaxItems < 0 || req.MaxItems > maxBucketItems:
		return BucketObjects{}, fmt.Errorf("max_items vai de 1 a %d", maxBucketItems)
	}
	dir, err := buckets.CleanPath(req.Path)
	if err != nil {
		return BucketObjects{}, err
	}
	dir = strings.TrimSuffix(dir, "/")
	r, err := c.bucketReader(ctx, req.Bucket, req.Source)
	if err != nil {
		return BucketObjects{}, err
	}
	out, err := r.run(ctx, buckets.ListCommand(r.target, dir, req.Recursive, req.MaxItems), dir == "")
	if err != nil {
		return BucketObjects{}, err
	}
	list, truncated, err := buckets.ParseList(string(out), dir, req.MaxItems)
	if err != nil {
		return BucketObjects{}, err
	}
	// o nome dos arquivos nao vai pro log: pode ter dado pessoal
	c.deps.Logger.Info("listagem de bucket", "acao", "bucket-arquivos", "bucket", r.label, "itens", len(list))
	return BucketObjects{Bucket: r.label, Path: dir, Objects: list, Truncated: truncated}, nil
}

// ReadBucketObject le o comeco de um arquivo do bucket.
func (c *Core) ReadBucketObject(ctx context.Context, req BucketReadRequest) (BucketObject, error) {
	switch {
	case req.MaxBytes == 0:
		req.MaxBytes = defaultBucketRead
	case req.MaxBytes < 0 || req.MaxBytes > maxBucketRead:
		return BucketObject{}, fmt.Errorf("max_bytes vai de 1 a %d", maxBucketRead)
	}
	key, err := buckets.CleanPath(req.Key)
	if err != nil {
		return BucketObject{}, err
	}
	if key == "" || strings.HasSuffix(key, "/") {
		return BucketObject{}, errors.New("informe o arquivo (key), nao uma pasta: as pastas saem em bucket_objects")
	}
	r, err := c.bucketReader(ctx, req.Bucket, req.Source)
	if err != nil {
		return BucketObject{}, err
	}
	out, err := r.run(ctx, buckets.ReadCommand(r.target, key, req.MaxBytes), false)
	if err != nil {
		return BucketObject{}, err
	}
	st, body, truncated, err := buckets.ParseRead(out, req.MaxBytes)
	if err != nil {
		return BucketObject{}, err
	}
	obj := BucketObject{Bucket: r.label, Key: key, Size: st.Size, MimeType: st.MimeType, Modified: st.ModTime, Truncated: truncated}
	if text, ok := asText(body, truncated); ok {
		obj.Content = text
	} else {
		obj.Binary, obj.Truncated = true, false
	}
	c.deps.Logger.Info("leitura de arquivo do bucket", "acao", "bucket-leitura", "bucket", r.label, "bytes", len(body))
	return obj, nil
}

// asText diz se o conteudo e texto: UTF-8 sem byte zero (cortado no meio,
// a ultima letra pode ter ficado pela metade).
func asText(b []byte, truncated bool) (string, bool) {
	if bytes.IndexByte(b, 0) >= 0 {
		return "", false
	}
	if truncated {
		for i := 0; i < utf8.UTFMax && len(b) > 0 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	if !utf8.Valid(b) {
		return "", false
	}
	return string(b), true
}

// bucketReader e como o rclone chega num bucket pra ler.
type bucketReader struct {
	c      *Core
	target buckets.Target
	opts   docker.RunOptions
	// keys e a chave e o segredo, uma por linha (stdin do rclone)
	keys  string
	label string
	src   bool
}

// bucketReader monta a leitura de um bucket do cais (bucket) ou de outro S3
// (source, o endereco com a chave): um dos dois.
func (c *Core) bucketReader(ctx context.Context, bucket, source string) (bucketReader, error) {
	bucket, source = strings.TrimSpace(bucket), strings.TrimSpace(source)
	switch {
	case bucket != "" && source != "":
		return bucketReader{}, errors.New("informe bucket (um bucket do cais) ou source (outro S3), nao os dois")
	case source != "":
		src, err := buckets.ParseSource(source)
		if err != nil {
			return bucketReader{}, err
		}
		opts, err := c.rcloneOptions(ctx, &src)
		if err != nil {
			return bucketReader{}, err
		}
		return bucketReader{c: c, target: src.Target(), opts: opts, keys: src.AccessKey + "\n" + src.SecretKey + "\n", label: src.String(), src: true}, nil
	case bucket != "":
		if err := buckets.CheckName(bucket); err != nil {
			return bucketReader{}, err
		}
		if err := c.garageOn(); err != nil {
			return bucketReader{}, err
		}
		id, secret, err := c.bucketCredentials(bucket)
		if err != nil {
			return bucketReader{}, err
		}
		opts, _ := c.rcloneOptions(ctx, nil)
		return bucketReader{c: c, target: buckets.GarageTarget(bucket), opts: opts, keys: id + "\n" + secret + "\n", label: bucket}, nil
	}
	return bucketReader{}, errors.New("informe bucket (um bucket do cais, veja buckets_list) ou source (outro S3: https://chave:segredo@host:porta/bucket)")
}

// run roda o comando do rclone e devolve o stdout; o erro sai com a
// mensagem do rclone e a dica dos casos comuns.
// root: a listagem da raiz (nao achar e o bucket que nao existe).
func (r bucketReader) run(ctx context.Context, args []string, root bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, bucketReadTimeout)
	defer cancel()
	var out bytes.Buffer
	err := r.c.deps.RunContainer(ctx, r.opts, strings.NewReader(r.keys), &out, args...)
	if err == nil {
		return out.Bytes(), nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("lendo %s: sem resposta em %s", r.label, bucketReadTimeout)
	}
	msg := buckets.CleanLog(strings.TrimPrefix(err.Error(), "docker run "+buckets.CopyImage+": "))
	hint := ""
	switch m := strings.ToLower(msg); {
	case (strings.Contains(m, "not found") || strings.Contains(m, "nosuchbucket")) && root:
		hint = "\n\no bucket nao existe"
		if r.src {
			hint += " na origem: confira o nome no fim do endereco"
		}
	case strings.Contains(m, "not found") || strings.Contains(m, "nosuchkey"):
		hint = "\n\nnao existe no bucket: confira a pasta e o arquivo com bucket_objects"
	case r.src:
		hint = bucketSourceHint(msg)
	}
	return nil, fmt.Errorf("lendo %s: %s%s", r.label, msg, hint)
}

// garageOn recusa quando a stack do Garage esta desligada.
func (c *Core) garageOn() error {
	cfg, err := config.Load(c.deps.ConfigPath)
	if err != nil {
		return err
	}
	if !cfg.HasStack("garage") {
		return errors.New("a stack garage esta desligada: ligue na aba Infra")
	}
	return nil
}

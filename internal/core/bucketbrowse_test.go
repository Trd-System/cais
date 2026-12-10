package core

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/trdSystemDev/cais/internal/docker"
)

func TestImportarNoBucketQueExiste(t *testing.T) {
	c, f, calls := newBucketImportCore(t)
	ctx := context.Background()
	if _, err := c.CreateBucket(ctx, BucketRequest{Name: "fotos"}); err != nil {
		t.Fatal(err)
	}
	res, err := c.ImportBucket(ctx, BucketImportRequest{Bucket: "fotos", Source: "https://chave:segredo@s3.antigo.com.br/fotos"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 3 || res.Bytes != 2048 || res.Source != "chave@s3.antigo.com.br/fotos" {
		t.Errorf("resultado %+v", res)
	}
	// a chave do bucket do cais e a da origem pelo stdin
	if len(f.stdin) != 1 || f.stdin[0] != "chave\nsegredo\nGK5d0e\n6c9b79\n" {
		t.Errorf("stdin %q", f.stdin)
	}

	// falha: o bucket fica (com os arquivos que ja estavam)
	f.fail = true
	if _, err := c.ImportBucket(ctx, BucketImportRequest{Bucket: "fotos", Source: "https://chave:segredo@s3.antigo.com.br/fotos"}); err == nil ||
		strings.Contains(err.Error(), "segredo@") {
		t.Fatalf("erro: %v", err)
	}
	if strings.Contains(strings.Join(*calls, "|"), "bucket delete") {
		t.Errorf("apagou o bucket: %v", *calls)
	}
	if list, _ := c.Buckets(ctx); len(list) != 1 {
		t.Errorf("lista %+v", list)
	}

	if _, err := c.ImportBucket(ctx, BucketImportRequest{Bucket: "nao-existe", Source: "https://a:b@s3.x.com/y"}); err == nil || !strings.Contains(err.Error(), "nao existe") {
		t.Errorf("bucket que nao existe: %v", err)
	}
	if _, err := c.ImportBucket(ctx, BucketImportRequest{Bucket: "fotos"}); err == nil || !strings.Contains(err.Error(), "falta a origem") {
		t.Errorf("sem origem: %v", err)
	}
}

// fakeRclone responde a listagem e a leitura como o rclone
func fakeRclone(c *Core, out string, fail error) *[]string {
	var got []string
	c.deps.RunContainer = func(_ context.Context, _ docker.RunOptions, stdin io.Reader, stdout io.Writer, args ...string) error {
		in, _ := io.ReadAll(stdin)
		got = append(got, string(in)+"|"+strings.Join(args[3:], " "))
		if fail != nil {
			return fail
		}
		io.WriteString(stdout, out)
		return nil
	}
	return &got
}

func TestListarBucket(t *testing.T) {
	c, _, _ := newBucketImportCore(t)
	ctx := context.Background()
	if _, err := c.CreateBucket(ctx, BucketRequest{Name: "fotos"}); err != nil {
		t.Fatal(err)
	}
	got := fakeRclone(c, "a.txt\t3\t2024-05-01T10:00:00Z\nb.txt\t4\t2024-05-01T10:00:00Z\nc/\t-1\t2000-01-01T00:00:00Z\n", nil)
	res, err := c.BucketObjects(ctx, BucketObjectsRequest{Bucket: "fotos", Path: "/2024/", MaxItems: 2})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bucket != "fotos" || res.Path != "2024" || len(res.Objects) != 2 || !res.Truncated || res.Objects[0].Key != "2024/a.txt" {
		t.Errorf("%+v", res)
	}
	if want := "GK5d0e\n6c9b79\n|http://garage:3900 garage fotos/2024 3"; (*got)[0] != want {
		t.Errorf("rclone %q", (*got)[0])
	}

	// outro S3: a chave da origem
	res, err = c.BucketObjects(ctx, BucketObjectsRequest{Source: "https://chave:segredo@s3.antigo.com.br/site?region=sa-east-1"})
	if err != nil || res.Bucket != "chave@s3.antigo.com.br/site" || res.Truncated {
		t.Errorf("%+v %v", res, err)
	}
	if want := "chave\nsegredo\n|https://s3.antigo.com.br sa-east-1 site 101"; (*got)[1] != want {
		t.Errorf("rclone %q", (*got)[1])
	}

	for _, req := range []BucketObjectsRequest{{}, {Bucket: "fotos", Source: "https://a:b@x.com/y"}, {Bucket: "fotos", Path: "../x"}, {Bucket: "fotos", MaxItems: 1001}} {
		if _, err := c.BucketObjects(ctx, req); err == nil {
			t.Errorf("aceitou %+v", req)
		}
	}

	// erro do rclone, sem a data e com a dica
	fakeRclone(c, "", errors.New("docker run rclone/rclone:1.69.1: 2026/12/10 14:34:32 ERROR : : error listing: directory not found"))
	_, err = c.BucketObjects(ctx, BucketObjectsRequest{Source: "https://chave:segredo@s3.antigo.com.br/site"})
	if err == nil || !strings.Contains(err.Error(), "o bucket nao existe na origem") || strings.Contains(err.Error(), "2026/") || strings.Contains(err.Error(), "segredo") {
		t.Errorf("erro: %v", err)
	}
}

func TestLerArquivoDoBucket(t *testing.T) {
	c, _, _ := newBucketImportCore(t)
	ctx := context.Background()
	if _, err := c.CreateBucket(ctx, BucketRequest{Name: "fotos"}); err != nil {
		t.Fatal(err)
	}
	stat := `{"Path":"a.txt","Size":100,"MimeType":"text/plain","ModTime":"2024-05-01T10:00:00Z","IsDir":false}` + "\n"
	got := fakeRclone(c, stat+"olá mundo", nil)
	obj, err := c.ReadBucketObject(ctx, BucketReadRequest{Bucket: "fotos", Key: "docs/a.txt", MaxBytes: 3})
	if err != nil {
		t.Fatal(err)
	}
	// cortado no meio do á: a letra pela metade sai
	if obj.Content != "ol" || !obj.Truncated || obj.Binary || obj.Size != 100 || obj.MimeType != "text/plain" || obj.Key != "docs/a.txt" {
		t.Errorf("%+v", obj)
	}
	if want := "GK5d0e\n6c9b79\n|http://garage:3900 garage fotos/docs/a.txt docs/a.txt 4"; (*got)[0] != want {
		t.Errorf("rclone %q", (*got)[0])
	}

	fakeRclone(c, stat+"\x89PNG\x00\x01", nil)
	obj, err = c.ReadBucketObject(ctx, BucketReadRequest{Bucket: "fotos", Key: "logo.png"})
	if err != nil || !obj.Binary || obj.Content != "" {
		t.Errorf("binario: %+v %v", obj, err)
	}

	for _, req := range []BucketReadRequest{{Bucket: "fotos"}, {Bucket: "fotos", Key: "pasta/"}, {Bucket: "fotos", Key: "a", MaxBytes: 1 << 20}, {Key: "a"}} {
		if _, err := c.ReadBucketObject(ctx, req); err == nil {
			t.Errorf("aceitou %+v", req)
		}
	}
	fakeRclone(c, "", errors.New("docker run rclone/rclone:1.69.1: x.txt: object not found"))
	if _, err := c.ReadBucketObject(ctx, BucketReadRequest{Bucket: "fotos", Key: "x.txt"}); err == nil || !strings.Contains(err.Error(), "confira a pasta e o arquivo") {
		t.Errorf("nao existe: %v", err)
	}
}

func TestExportarBucket(t *testing.T) {
	c, f, calls := newBucketImportCore(t)
	ctx := context.Background()
	if _, err := c.CreateBucket(ctx, BucketRequest{Name: "sinalronda"}); err != nil {
		t.Fatal(err)
	}
	dst := "https://chave:segredo@conta.r2.cloudflarestorage.com/sinalronda?region=auto"
	res, err := c.ExportBucket(ctx, BucketExportRequest{Bucket: "sinalronda", Destination: dst})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 3 || res.Bytes != 2048 || res.Destination != "chave@conta.r2.cloudflarestorage.com/sinalronda" {
		t.Errorf("resultado %+v", res)
	}
	// do Garage pro R2: a chave do Garage primeiro, a do destino depois
	if len(f.stdin) != 1 || f.stdin[0] != "GK5d0e\n6c9b79\nchave\nsegredo\n" {
		t.Errorf("stdin %q", f.stdin)
	}
	want := []string{"sh", "http://garage:3900", "garage", "sinalronda", "https://conta.r2.cloudflarestorage.com", "auto", "sinalronda", "Other", "Cloudflare"}
	if got := f.args[0][2:]; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("args %v", got)
	}
	if args := strings.Join(f.args[0], " "); strings.Contains(args, "segredo") || strings.Contains(args, "6c9b79") {
		t.Errorf("segredo na linha de comando: %s", args)
	}

	// falha: nada e apagado, nem aqui nem la; o erro fala do destino
	f.fail = true
	_, err = c.ExportBucket(ctx, BucketExportRequest{Bucket: "sinalronda", Destination: dst})
	if err == nil || !strings.Contains(err.Error(), "copiando pra chave@conta.r2") || !strings.Contains(err.Error(), "chave ou segredo do destino") || strings.Contains(err.Error(), "segredo@") {
		t.Fatalf("erro: %v", err)
	}
	if got := strings.Join(*calls, "|"); strings.Contains(got, "delete") || len(f.args) != 2 {
		t.Errorf("apagou algo: %s %v", got, f.args)
	}

	for _, req := range []BucketExportRequest{
		{Bucket: "sinalronda"},
		{Bucket: "nao-existe", Destination: dst},
		{Bucket: "sinalronda", Destination: "http://a:b@garage:3900/outro"},
		{Bucket: "sinalronda", Destination: "https://conta.r2.cloudflarestorage.com/x"},
	} {
		if _, err := c.ExportBucket(ctx, req); err == nil {
			t.Errorf("aceitou %+v", req)
		} else if strings.Contains(err.Error(), "origem") {
			t.Errorf("erro fala de origem: %v", err)
		}
	}
}

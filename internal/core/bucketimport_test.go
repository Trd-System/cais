package core

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/trdSystemDev/cais/internal/buckets"
	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/docker"
)

// fakeCopy finge o container do rclone: guarda o que recebeu e escreve o
// log em JSON; fail faz a copia falhar com um erro do rclone.
type fakeCopy struct {
	runs  []docker.RunOptions
	args  [][]string
	stdin []string
	fail  bool
}

func (f *fakeCopy) run(_ context.Context, opts docker.RunOptions, stdin io.Reader, stdout io.Writer, args ...string) error {
	in, _ := io.ReadAll(stdin)
	f.runs, f.args, f.stdin = append(f.runs, opts), append(f.args, args), append(f.stdin, string(in))
	if strings.Contains(strings.Join(args, " "), "rclone copy") {
		io.WriteString(stdout, "Unable to find image 'rclone/rclone:1.69.1' locally\n")
		io.WriteString(stdout, `{"level":"notice","msg":"x","stats":{"bytes":2048,"transfers":3}}`+"\n")
		if f.fail {
			io.WriteString(stdout, `{"level":"error","msg":"Failed to copy: SignatureDoesNotMatch"}`+"\n")
			return errors.New("docker run rclone/rclone:1.69.1: exit status 1")
		}
	}
	return nil
}

func newBucketImportCore(t *testing.T) (*Core, *fakeCopy, *[]string) {
	t.Helper()
	c, _, _ := newAppsCore(t)
	ctx := context.Background()
	var calls []string
	c.deps.Exec = func(_ context.Context, container string, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if len(args) > 2 && args[1] == "key" && args[2] == "create" {
			return "Key ID:              GK5d0e\nSecret key:          6c9b79\n", nil
		}
		return "", nil
	}
	f := &fakeCopy{}
	c.deps.RunContainer = f.run
	c.deps.ContainerNetworks = func(_ context.Context, name string) ([]string, bool) {
		if name == "sinalronda-storage-1" {
			return []string{"garage_network", "sinalronda_sinalronda_network"}, true
		}
		return nil, false
	}
	cfg, err := config.Load(c.deps.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Stacks, cfg.Hosts.S3 = append(cfg.Stacks, "proxy", "garage"), "s3.exemplo.com.br"
	if err := c.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	return c, f, &calls
}

func TestImportarBucket(t *testing.T) {
	c, f, _ := newBucketImportCore(t)
	ctx := context.Background()
	src := "http://minioadmin:segredo/da@origem@sinalronda-storage-1:9000/sinalronda?region=sa-east-1"
	info, err := c.CreateBucket(ctx, BucketRequest{Name: "sinalronda", Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if info.Imported != "minioadmin@sinalronda-storage-1:9000/sinalronda" || info.ImportedFiles != 3 || info.ImportedBytes != 2048 {
		t.Errorf("info %+v", info)
	}
	if len(f.runs) != 1 {
		t.Fatalf("containers: %+v", f.runs)
	}
	// a copia entra na rede do Garage e nas da origem (sem repetir)
	if want := []string{"garage_network", "sinalronda_sinalronda_network"}; !reflect.DeepEqual(f.runs[0].Networks, want) ||
		f.runs[0].Image != buckets.CopyImage {
		t.Errorf("run %+v", f.runs[0])
	}
	// chaves so pelo stdin
	if f.stdin[0] != "minioadmin\nsegredo/da@origem\nGK5d0e\n6c9b79\n" {
		t.Errorf("stdin %q", f.stdin[0])
	}
	if args := strings.Join(f.args[0], " "); strings.Contains(args, "segredo") || strings.Contains(args, "6c9b79") {
		t.Errorf("segredo na linha de comando: %s", args)
	}
	list, err := c.Buckets(ctx)
	if err != nil || len(list) != 1 || list[0].Name != "sinalronda" {
		t.Errorf("lista %+v %v", list, err)
	}
	if st, _ := c.Snapshot(ctx); st.Import != nil {
		t.Errorf("andamento ficou no estado: %+v", st.Import)
	}
}

func TestImportarBucketFalhaApagaOBucket(t *testing.T) {
	c, f, calls := newBucketImportCore(t)
	f.fail = true
	ctx := context.Background()
	_, err := c.CreateBucket(ctx, BucketRequest{Name: "fotos", Source: "https://chave:segredo@s3.antigo.com.br/fotos"})
	if err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") || !strings.Contains(err.Error(), "chave ou segredo") {
		t.Fatalf("erro: %v", err)
	}
	if strings.Contains(err.Error(), "segredo@") {
		t.Errorf("segredo no erro: %v", err)
	}
	// origem publica: so a rede do Garage; depois da falha, limpa e exclui
	if len(f.runs) != 2 || !reflect.DeepEqual(f.runs[0].Networks, []string{"garage_network"}) ||
		!strings.Contains(strings.Join(f.args[1], " "), "rclone delete") {
		t.Fatalf("containers %+v %v", f.runs, f.args)
	}
	if got := strings.Join(*calls, "|"); !strings.Contains(got, "bucket delete --yes fotos") || !strings.Contains(got, "key delete --yes GK5d0e") {
		t.Errorf("nao excluiu o bucket: %s", got)
	}
	if list, _ := c.Buckets(ctx); len(list) != 0 {
		t.Errorf("bucket ficou na lista: %+v", list)
	}
	// o nome fica livre pra tentar de novo
	f.fail = false
	if _, err := c.CreateBucket(ctx, BucketRequest{Name: "fotos", Source: "https://chave:segredo@s3.antigo.com.br/fotos"}); err != nil {
		t.Errorf("de novo: %v", err)
	}
}

func TestImportarBucketContainerQueNaoExiste(t *testing.T) {
	c, f, _ := newBucketImportCore(t)
	_, err := c.CreateBucket(context.Background(), BucketRequest{Name: "fotos", Source: "http://a:b@minio-velho:9000/fotos"})
	if err == nil || !strings.Contains(err.Error(), "nao achei o container minio-velho") {
		t.Fatalf("erro: %v", err)
	}
	if len(f.runs) != 1 || !strings.Contains(strings.Join(f.args[0], " "), "rclone delete") {
		t.Errorf("containers %+v", f.args)
	}
}

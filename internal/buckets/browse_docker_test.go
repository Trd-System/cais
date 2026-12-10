package buckets

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/trdSystemDev/cais/internal/docker"
)

// Listagem e leitura de verdade com o rclone da CopyImage num MinIO (com
// regiao propria e segredo com / e @): pasta, recursive, o limite, texto,
// binario, pasta no lugar de arquivo e arquivo que nao existe.
//
//	CAIS_DOCKER_TEST=1 go test ./internal/buckets -run Docker -v
func TestListaELeituraDocker(t *testing.T) {
	if os.Getenv("CAIS_DOCKER_TEST") != "1" {
		t.Skip("precisa de docker: CAIS_DOCKER_TEST=1 go test ./internal/buckets -run Docker")
	}
	ctx := context.Background()
	suffix := time.Now().Format("150405")
	net, minio := Network+"-lista-"+suffix, "minio-lista-"+suffix
	const segredo = "s3gr/edo@origem"
	sh := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	sh("network", "create", net)
	t.Cleanup(func() {
		exec.Command("docker", "rm", "-f", minio).Run()
		exec.Command("docker", "network", "rm", net).Run()
	})
	sh("run", "-d", "--name", minio, "--network", net, "-e", "MINIO_ROOT_USER=origem", "-e", "MINIO_ROOT_PASSWORD="+segredo,
		"-e", "MINIO_REGION_NAME=sa-east-1", "elestio/minio:latest", "server", "/data")
	src, err := ParseSource("http://origem:" + segredo + "@" + minio + ":9000/site?region=sa-east-1")
	if err != nil {
		t.Fatal(err)
	}
	opts := docker.RunOptions{Image: CopyImage, Entrypoint: "sh", Networks: []string{net}}
	run := func(args []string) (string, error) {
		var out bytes.Buffer
		err := docker.RunStream(ctx, opts, strings.NewReader("origem\n"+segredo+"\n"), &out, args...)
		return out.String(), err
	}
	prep := remoteEnv + `rclone mkdir r:site && printf 'ola\nmundo' | rclone rcat r:site/leia.txt &&
printf '\000\001\002' | rclone rcat r:site/img/logo.png &&
for i in 1 2 3; do echo foto $i | rclone rcat r:site/img/fotos/$i.txt; done`
	var perr error
	for range 30 {
		if _, perr = run([]string{"-c", prep, "sh", src.Endpoint, src.Region}); perr == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if perr != nil {
		t.Fatalf("preparando: %v", perr)
	}

	list := func(dir string, recursive bool, limit int) ([]Object, bool) {
		t.Helper()
		out, err := run(ListCommand(src.Target(), dir, recursive, limit))
		if err != nil {
			t.Fatalf("lista %s: %v", dir, err)
		}
		l, truncated, err := ParseList(out, dir, limit)
		if err != nil {
			t.Fatal(err)
		}
		return l, truncated
	}
	keys := func(l []Object) string {
		var k []string
		for _, o := range l {
			k = append(k, o.Key)
		}
		return strings.Join(k, ",")
	}
	if l, tr := list("", false, 100); keys(l) != "img/,leia.txt" || tr || l[1].Size != 9 || l[1].Modified.IsZero() {
		t.Errorf("raiz: %+v %v", l, tr)
	}
	if l, tr := list("img", true, 100); keys(l) != "img/fotos/1.txt,img/fotos/2.txt,img/fotos/3.txt,img/logo.png" || tr {
		t.Errorf("recursive: %s %v", keys(l), tr)
	}
	if l, tr := list("img", true, 2); len(l) != 2 || !tr {
		t.Errorf("limite: %s %v", keys(l), tr)
	}
	if _, err := run(ListCommand(src.Target(), "nao-existe", false, 10)); err != nil {
		t.Logf("pasta que nao existe: %v", err)
	}
	bad := src
	bad.Bucket = "outro"
	if _, err := run(ListCommand(bad.Target(), "", false, 10)); err == nil {
		t.Error("bucket que nao existe: sem erro")
	} else {
		t.Logf("bucket que nao existe: %v", err)
	}

	read := func(key string, max int64) (Stat, []byte, bool, error) {
		out, err := run(ReadCommand(src.Target(), key, max))
		if err != nil {
			return Stat{}, nil, false, err
		}
		return ParseRead([]byte(out), max)
	}
	if st, body, tr, err := read("leia.txt", 100); err != nil || string(body) != "ola\nmundo" || tr || st.Size != 9 {
		t.Errorf("texto: %+v %q %v %v", st, body, tr, err)
	}
	if _, body, tr, err := read("leia.txt", 3); err != nil || string(body) != "ola" || !tr {
		t.Errorf("cortado: %q %v %v", body, tr, err)
	}
	if _, body, _, err := read("img/logo.png", 100); err != nil || !bytes.Equal(body, []byte{0, 1, 2}) {
		t.Errorf("binario: %q %v", body, err)
	}
	if _, _, _, err := read("img", 100); err == nil || !strings.Contains(err.Error(), "e uma pasta") {
		t.Errorf("pasta: %v", err)
	}
	if _, _, _, err := read("nao-existe.txt", 100); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("arquivo que nao existe: %v", err)
	} else {
		t.Logf("arquivo que nao existe: %v", err)
	}
}

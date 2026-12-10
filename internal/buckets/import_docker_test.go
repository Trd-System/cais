package buckets

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/trdSystemDev/cais/internal/docker"
)

// Copia de verdade com o rclone da CopyImage: a origem e um MinIO com
// regiao propria e segredo com / e @; o destino faz o papel do Garage (um
// MinIO chamado garage na porta 3900, regiao garage, numa rede com o nome
// da do Garage). Confere os arquivos copiados e o andamento no log.
//
//	CAIS_DOCKER_TEST=1 go test ./internal/buckets -run Docker -v
func TestCopiaDeBucketDocker(t *testing.T) {
	if os.Getenv("CAIS_DOCKER_TEST") != "1" {
		t.Skip("precisa de docker: CAIS_DOCKER_TEST=1 go test ./internal/buckets -run Docker")
	}
	ctx := context.Background()
	sh := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	suffix := time.Now().Format("150405")
	net, origem, destino := Network+"-teste-"+suffix, "minio-origem-"+suffix, "garage-teste-"+suffix
	const segredo = "s3gr/edo@origem"
	const minioImage = "elestio/minio:latest"
	sh("network", "create", net)
	t.Cleanup(func() {
		exec.Command("docker", "rm", "-f", origem, destino).Run()
		exec.Command("docker", "network", "rm", net).Run()
	})
	sh("run", "-d", "--name", origem, "--network", net, "-e", "MINIO_ROOT_USER=origem", "-e", "MINIO_ROOT_PASSWORD="+segredo,
		"-e", "MINIO_REGION_NAME=sa-east-1", minioImage, "server", "/data")
	sh("run", "-d", "--name", destino, "--network", net, "--network-alias", "garage", "-e", "MINIO_ROOT_USER=GKteste",
		"-e", "MINIO_ROOT_PASSWORD=segredo-do-garage", "-e", "MINIO_REGION_NAME="+Region, minioImage, "server", "/data", "--address", ":3900")
	// cliente S3: o proprio rclone, com as duas pontas configuradas
	rcl := func(script string) (string, error) {
		env := `export RCLONE_CONFIG_O_TYPE=s3 RCLONE_CONFIG_O_PROVIDER=Other RCLONE_CONFIG_O_ENDPOINT=http://` + origem + `:9000
export RCLONE_CONFIG_O_REGION=sa-east-1 RCLONE_CONFIG_O_ACCESS_KEY_ID=origem RCLONE_CONFIG_O_SECRET_ACCESS_KEY='` + segredo + `'
export RCLONE_CONFIG_G_TYPE=s3 RCLONE_CONFIG_G_PROVIDER=Other RCLONE_CONFIG_G_ENDPOINT=http://garage:3900
export RCLONE_CONFIG_G_REGION=garage RCLONE_CONFIG_G_ACCESS_KEY_ID=GKteste RCLONE_CONFIG_G_SECRET_ACCESS_KEY=segredo-do-garage
`
		out, err := exec.Command("docker", "run", "--rm", "--network", net, "--entrypoint", "sh", CopyImage, "-c", env+script).CombinedOutput()
		return string(out), err
	}
	var perr error
	for range 30 {
		if _, perr = rcl("rclone mkdir o:fotos && rclone mkdir g:fotos-novo && for i in 1 2 3; do echo arquivo $i | rclone rcat o:fotos/pasta/$i.txt; done"); perr == nil {
			break
		}
		time.Sleep(time.Second)
	}
	if perr != nil {
		t.Fatalf("preparando a origem: %v", perr)
	}

	src, err := ParseSource("http://origem:" + segredo + "@" + origem + ":9000/fotos?region=sa-east-1")
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	var last CopyStats
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			if l, ok := ParseCopyLog(sc.Text()); ok && l.Stats != nil {
				last = *l.Stats
			}
		}
	}()
	stdin := strings.NewReader("origem\n" + segredo + "\nGKteste\nsegredo-do-garage\n")
	err = docker.RunStream(ctx, docker.RunOptions{Image: CopyImage, Entrypoint: "sh", Networks: []string{net}}, stdin, pw, CopyCommand(src.Target(), GarageTarget("fotos-novo"))...)
	pw.Close()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if last.Transfers != 3 || last.Bytes == 0 {
		t.Errorf("andamento: %+v", last)
	}
	out, _ := rcl("rclone cat g:fotos-novo/pasta/2.txt")
	if !strings.Contains(out, "arquivo 2") {
		t.Errorf("arquivo copiado: %q", out)
	}

	// exportacao: do Garage pra origem, de volta; o que mudou la e trocado,
	// o que so existe la fica, e o igual e pulado
	if _, err := rcl("echo novo | rclone rcat g:fotos-novo/pasta/novo.txt && echo mudou | rclone rcat g:fotos-novo/pasta/1.txt && echo so-la | rclone rcat o:fotos/so-la.txt"); err != nil {
		t.Fatal(err)
	}
	pr, pw = io.Pipe()
	last = CopyStats{}
	done = make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			if l, ok := ParseCopyLog(sc.Text()); ok && l.Stats != nil {
				last = *l.Stats
			}
		}
	}()
	stdin = strings.NewReader("GKteste\nsegredo-do-garage\norigem\n" + segredo + "\n")
	err = docker.RunStream(ctx, docker.RunOptions{Image: CopyImage, Entrypoint: "sh", Networks: []string{net}}, stdin, pw, CopyCommand(GarageTarget("fotos-novo"), src.Target())...)
	pw.Close()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	if last.Transfers != 2 {
		t.Errorf("exportacao: %+v (esperava so o novo e o que mudou)", last)
	}
	out, _ = rcl("for f in pasta/novo.txt pasta/1.txt so-la.txt; do rclone cat o:fotos/$f; done")
	if !strings.Contains(out, "novo") || !strings.Contains(out, "mudou") || !strings.Contains(out, "so-la") {
		t.Errorf("exportado: %q", out)
	}

	// limpeza (importacao que falhou): o bucket fica vazio
	err = docker.RunStream(ctx, docker.RunOptions{Image: CopyImage, Entrypoint: "sh", Networks: []string{net}},
		strings.NewReader("GKteste\nsegredo-do-garage\n"), io.Discard, CleanCommand("fotos-novo")...)
	if err != nil {
		t.Fatal(err)
	}
	out, _ = rcl("rclone ls g:fotos-novo 2>/dev/null | wc -l")
	if strings.TrimSpace(out) != "0" {
		t.Errorf("sobrou no bucket: %q", out)
	}
}

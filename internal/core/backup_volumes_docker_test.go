package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trdSystemDev/cais/internal/docker"
)

// Com o docker de verdade: um app gravando o tempo todo e pausado, copiado,
// estragado e restaurado; depois o volume some (VPS nova) e volta antes do
// up, que o adota. Le a pasta dos volumes, entao precisa ser root na maquina
// do docker. Num docker descartavel:
//
//	CGO_ENABLED=0 go test -c -o /tmp/core.test ./internal/core
//	docker run -d --privileged --name cais-dind docker:dind
//	docker cp /tmp/core.test cais-dind:/core.test
//	docker exec -e CAIS_DOCKER_TEST=1 cais-dind /core.test -test.run VolumesDocker -test.v
func TestBackupVolumesDocker(t *testing.T) {
	if os.Getenv("CAIS_DOCKER_TEST") != "1" || os.Geteuid() != 0 {
		t.Skip("precisa de docker e root: veja o comentario do teste")
	}
	c, s, _, root := newBackupCore(t)
	c.deps.Volumes = docker.CLI{}
	c.deps.Now = time.Now
	ctx := context.Background()
	priv := setupBackup(t, c, s)
	file := filepath.Join(root, "compose.yml")
	put(t, file, `name: loja
services:
  web:
    image: busybox:1.37
    init: true
    command: sh -c 'while true; do date +%N >> /d/log; sleep 0.01; done'
    volumes: ["dados:/d"]
volumes:
  dados: {}
`)
	compose := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", append([]string{"compose", "-f", file}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("compose %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	t.Cleanup(func() { exec.Command("docker", "compose", "-f", file, "down", "-v", "-t", "1").Run() })
	compose("up", "-d")
	compose("exec", "web", "sh", "-c", "echo original > /d/foto; chown 1234:5678 /d/foto; chmod 640 /d/foto")

	run1, err := c.RunBackup(ctx)
	if err != nil || run1.Volumes != 1 || run1.VolumeFiles != 2 {
		t.Fatalf("backup %+v %v", run1, err)
	}
	if out := compose("ps", "--format", "{{.State}}"); strings.TrimSpace(out) != "running" {
		t.Fatalf("depois do backup: %q", out)
	}
	compose("exec", "web", "sh", "-c", "echo estragada > /d/foto; touch /d/lixo")
	stat := func() string {
		return strings.TrimSpace(compose("exec", "web", "sh", "-c", "cat /d/foto; stat -c '%u:%g %a' /d/foto; ls /d"))
	}
	const want = "original\n1234:5678 640\nfoto\nlog"
	req := RestoreRequest{File: run1.File, Identity: priv, Items: []string{"volumes/loja"}}
	if _, err := c.RestoreBackup(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := stat(); got != want {
		t.Errorf("restaurado:\n%s", got)
	}

	// VPS nova: o volume nao existe
	compose("down", "-v", "-t", "1")
	if _, err := c.RestoreBackup(ctx, req); err == nil || !strings.Contains(err.Error(), "nao existe na VPS") {
		t.Errorf("restore sem o volume: %v", err)
	}
	folder := c.loadBackupDisk().Folder
	d, err := c.store(c.backupProvider())
	if err != nil {
		t.Fatal(err)
	}
	cb, err := c.openCloud(ctx, d, []string{folder}, run1.File, priv)
	if err != nil {
		t.Fatal(err)
	}
	defer cb.Close()
	sets, _, err := unpackBackup(cb, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.restoreSet(ctx, sets["loja"], cb, true); err != nil {
		t.Fatal(err)
	}
	if out := compose("up", "-d"); strings.Contains(out, "WARN") || strings.Contains(strings.ToLower(out), "recreate") || strings.Contains(out, "already exists") {
		t.Errorf("o compose nao adotou o volume:\n%s", out)
	}
	if got := stat(); got != want {
		t.Errorf("volume recriado:\n%s", got)
	}
}

package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Labels que o compose poe nos volumes.
const (
	labelProject = "com.docker.compose.project"
	labelVolume  = "com.docker.compose.volume"
)

// Volume e um volume nomeado do docker.
type Volume struct {
	Name       string            `json:"Name"`
	Driver     string            `json:"Driver"`
	Mountpoint string            `json:"Mountpoint"`
	Labels     map[string]string `json:"Labels"`
	Options    map[string]string `json:"Options"`
}

// Project e o projeto compose dono do volume.
func (v Volume) Project() string { return v.Labels[labelProject] }

// Tmpfs diz se o volume vive na memoria: nao ha o que guardar.
func (v Volume) Tmpfs() bool { return v.Options["type"] == "tmpfs" }

// Volumes lista os volumes nomeados dos projetos compose.
func (CLI) Volumes(ctx context.Context) ([]Volume, error) { return listVolumes(ctx, execRunner) }

func listVolumes(ctx context.Context, run runner) ([]Volume, error) {
	out, err := run(ctx, "docker", "volume", "ls", "-q", "--filter", "label="+labelVolume)
	if err != nil {
		return nil, fmt.Errorf("docker volume ls: %w", tail(err, 5))
	}
	names := strings.Fields(out)
	if len(names) == 0 {
		return nil, nil
	}
	out, err = run(ctx, "docker", append([]string{"volume", "inspect"}, names...)...)
	if err != nil {
		return nil, fmt.Errorf("docker volume inspect: %w", tail(err, 5))
	}
	var vs []Volume
	if err := json.Unmarshal([]byte(out), &vs); err != nil {
		return nil, fmt.Errorf("docker volume inspect: %w", err)
	}
	slices.SortFunc(vs, func(a, b Volume) int { return strings.Compare(a.Name, b.Name) })
	return vs, nil
}

// CreateVolume cria o volume (se ja existe, fica como esta) com os labels
// do compose: o up do app o adota como dele.
func (CLI) CreateVolume(ctx context.Context, name string, labels map[string]string) (Volume, error) {
	args := []string{"volume", "create"}
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		args = append(args, "--label", k+"="+labels[k])
	}
	if _, err := execRunner(ctx, "docker", append(args, "--", name)...); err != nil {
		return Volume{}, fmt.Errorf("docker volume create %s: %w", name, tail(err, 5))
	}
	out, err := execRunner(ctx, "docker", "volume", "inspect", "--", name)
	if err != nil {
		return Volume{}, fmt.Errorf("docker volume inspect %s: %w", name, tail(err, 5))
	}
	var vs []Volume
	if err := json.Unmarshal([]byte(out), &vs); err != nil || len(vs) != 1 {
		return Volume{}, fmt.Errorf("docker volume inspect %s: resposta inesperada", name)
	}
	return vs[0], nil
}

// VolumeUsers sao os containers rodando que montam algum dos volumes.
func (CLI) VolumeUsers(ctx context.Context, volumes []string) ([]string, error) {
	args := []string{"ps", "-q", "--no-trunc", "--filter", "status=running"}
	for _, v := range volumes {
		args = append(args, "--filter", "volume="+v)
	}
	out, err := execRunner(ctx, "docker", args...)
	if err != nil {
		return nil, fmt.Errorf("docker ps: %w", tail(err, 5))
	}
	return strings.Fields(out), nil
}

// Pause congela os containers; se um falha, os ja congelados voltam com o
// Unpause de quem chamou.
func (CLI) Pause(ctx context.Context, ids []string) error {
	return containers(ctx, "pause", ids)
}

// Unpause descongela os containers que estao pausados; os outros (ja
// voltaram, ja foram removidos) ficam como estao.
func (CLI) Unpause(ctx context.Context, ids []string) error {
	out, err := execRunner(ctx, "docker", "ps", "-q", "--no-trunc", "--filter", "status=paused")
	if err != nil {
		return fmt.Errorf("docker ps: %w", tail(err, 5))
	}
	paused := strings.Fields(out)
	return containers(ctx, "unpause", slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !slices.Contains(paused, id) }))
}

// StopContainers e StartContainers param e iniciam containers sem recriar.
func (CLI) StopContainers(ctx context.Context, ids []string) error {
	return containers(ctx, "stop", ids)
}

func (CLI) StartContainers(ctx context.Context, ids []string) error {
	return containers(ctx, "start", ids)
}

func containers(ctx context.Context, action string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if _, err := execRunner(ctx, "docker", append([]string{action}, ids...)...); err != nil {
		return fmt.Errorf("docker %s: %w", action, tail(err, 5))
	}
	return nil
}

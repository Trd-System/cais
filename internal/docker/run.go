package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// RunOptions e um container de uma vez (docker run --rm): a imagem, o
// entrypoint (vazio: o da imagem) e as redes em que ele entra.
type RunOptions struct {
	Image      string
	Entrypoint string
	Networks   []string
}

// RunStream roda um container de uma vez ligando stdin e stdout direto
// (copia de bucket). O container some no fim, dando certo ou nao; cancelar
// ctx mata o docker run, e o --rm leva o container junto.
func RunStream(ctx context.Context, opts RunOptions, stdin io.Reader, stdout io.Writer, args ...string) error {
	flags := []string{"run", "--rm", "-i", "--log-driver", "none"}
	if opts.Entrypoint != "" {
		flags = append(flags, "--entrypoint", opts.Entrypoint)
	}
	for _, n := range opts.Networks {
		flags = append(flags, "--network", n)
	}
	cmd := command(ctx, "docker", append(append(flags, opts.Image), args...)...)
	cmd.Stdin, cmd.Stdout = stdin, stdout
	stderr := &tailBuffer{limit: stderrLimit}
	cmd.Stderr = stderr
	if err := run(ctx, cmd); err != nil {
		err = &CmdError{Args: cmd.Args, Stderr: strings.TrimSpace(stderr.String()), Err: err}
		return fmt.Errorf("docker run %s: %w", opts.Image, tail(err, 5))
	}
	return nil
}

// ContainerNetworks sao as redes de um container, em ordem alfabetica; ok e
// false se nao ha container com esse nome.
func ContainerNetworks(ctx context.Context, name string) ([]string, bool) {
	out, err := execRunner(ctx, "docker", "inspect", "--type", "container", "--format", "{{json .NetworkSettings.Networks}}", name)
	if err != nil {
		return nil, false
	}
	var nets map[string]json.RawMessage
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &nets) != nil {
		return nil, true
	}
	var names []string
	for n := range nets {
		names = append(names, n)
	}
	sort.Strings(names)
	return names, true
}

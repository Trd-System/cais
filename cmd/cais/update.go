package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/trdSystemDev/cais/internal/core"
)

// updateWait e quanto o cais update espera o daemon voltar na versao nova;
// updatePoll, de quanto em quanto tempo pergunta (trocados nos testes).
var (
	updateWait = 10 * time.Minute
	updatePoll = 2 * time.Second
	// updateEvery e de quanto em quanto tempo o andamento repete sem mudar
	// de passo (o download)
	updateEvery = 10 * time.Second
)

// runUpdate pede ao daemon a atualizacao (o install.sh do release, como
// root, numa unidade do systemd) e espera ele voltar na versao nova. Pelo
// daemon, funciona sem sudo: ssh cais@vps update.
func (e *cli) runUpdate(args []string) error {
	fs, socket := e.newFlags("update")
	version := fs.String("version", "", "tag do release (padrao: o mais novo); serve pra voltar de versao")
	if err := e.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("uso: cais update [-version v0.5.3]")
	}
	c, err := e.connect(*socket)
	if err != nil {
		// sem o socket, nao tem daemon: o cais do computador ou de uma VPS
		// so com o binario (--client) se atualiza sozinho
		if _, serr := os.Stat(*socket); os.IsNotExist(serr) {
			return e.updateBinary(*version)
		}
		return err
	}
	r, err := c.UpdateCais(context.Background(), *version)
	c.Close()
	if err != nil {
		return err
	}
	if !r.Started {
		fmt.Fprintf(e.out, "o cais ja esta na %s\n", r.To)
		return nil
	}
	fmt.Fprintf(e.out, "Atualizando de %s pra %s: os apps e os bancos continuam no ar, so o daemon reinicia.\n", r.From, r.To)
	deadline := time.Now().Add(updateWait)
	var step string
	var printed time.Time
	for time.Now().Before(deadline) {
		time.Sleep(updatePoll)
		if v := e.daemonVersion(*socket); v == r.To {
			fmt.Fprintf(e.out, "Pronto: o cais esta na %s.\n", r.To)
			return nil
		}
		// o andamento: uma linha quando o passo muda, e a cada 10s no download
		u := e.updateProgress(*socket)
		if u == nil || u.To != r.To {
			continue
		}
		if u.Error != "" {
			return fmt.Errorf("a atualizacao pra %s falhou (o cais segue na %s): %s", u.To, u.From, u.Error)
		}
		if u.Step != step || time.Since(printed) >= updateEvery {
			step, printed = u.Step, time.Now()
			fmt.Fprintln(e.out, "  "+u.Line(time.Now()))
		}
	}
	return fmt.Errorf("o daemon nao voltou na %s em %s (um deploy ou backup em andamento segura o reinicio); acompanhe com: sudo journalctl -u %s -u cais",
		r.To, updateWait, core.UpdateUnit)
}

// daemonVersion e a versao do daemon no ar (vazia: fora do ar, reiniciando).
func (e *cli) daemonVersion(socket string) string {
	c, err := e.connect(socket)
	if err != nil {
		return ""
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	h, err := c.CheckHealth(ctx)
	if err != nil {
		return ""
	}
	return h.Version
}

// updateProgress e o andamento da atualizacao no estado do daemon (nil: fora
// do ar, reiniciando, ou nenhuma).
func (e *cli) updateProgress(socket string) *core.UpdateProgress {
	c, err := e.connect(socket)
	if err != nil {
		return nil
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := c.Snapshot(ctx)
	if err != nil {
		return nil
	}
	return st.Update
}

// releasesURL e de onde vem o install.sh (o mesmo repositorio do
// Verificar/Atualizar); CAIS_RELEASE_URL troca, como no install.sh.
func releasesURL() string {
	return cmpOr(os.Getenv("CAIS_RELEASE_URL"), "https://github.com/Trd-System/cais/releases")
}

// updateBinary e o cais update sem o daemon (o seu computador, ou uma VPS
// so com o binario, como a do cofre): roda o install.sh do release com
// --client, que baixa, confere o SHA-256 e troca este binario no lugar.
func (e *cli) updateBinary(want string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	if !writableDir(dir) {
		return fmt.Errorf("sem o daemon, o cais update troca o binario em %s, e la voce nao tem permissao de escrita: rode com sudo (sudo cais update)", dir)
	}
	fmt.Fprintf(e.out, "Sem o daemon aqui: atualizando so o binario (%s, hoje na %s).\n", exe, version)
	install := e.installClient
	if install == nil {
		install = runInstallClient
	}
	return install(want, dir, e.out, e.err)
}

// writableDir diz se da pra criar arquivo em dir (o install.sh troca o
// binario por um cais.new ao lado).
func writableDir(dir string) bool {
	f, err := os.CreateTemp(dir, ".cais-update-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

// runInstallClient baixa o install.sh do release pedido (vazio: o mais
// novo) e roda com --client e CAIS_BIN_DIR=dir.
func runInstallClient(want, dir string, out, errw io.Writer) error {
	url := releasesURL() + "/latest/download/install.sh"
	if want != "" {
		url = releasesURL() + "/download/" + want + "/install.sh"
	}
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Get(url)
	if err != nil {
		return fmt.Errorf("baixando o install.sh: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("baixando o install.sh de %s: %s (confira se ha release publicado com essa versao)", url, resp.Status)
	}
	tmp, err := os.CreateTemp("", "cais-install-*.sh")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, io.LimitReader(resp.Body, 1<<20))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("baixando o install.sh: %w", err)
	}
	args := []string{tmp.Name(), "--client"}
	if want != "" {
		args = append(args, "--version", want)
	}
	cmd := exec.Command("sh", args...)
	cmd.Env = append(os.Environ(), "CAIS_BIN_DIR="+dir)
	cmd.Stdout, cmd.Stderr = out, errw
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("o install.sh falhou (o binario continua o de antes): %w", err)
	}
	return nil
}

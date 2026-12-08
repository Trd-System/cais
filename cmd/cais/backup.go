package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/trdSystemDev/cais/internal/backup"
	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/databases"
)

// runBackup configura e roda o backup (bancos e estado do cais, pro Google
// Drive ou OneDrive) e devolve databases de um backup. "open" nao usa o daemon: abre um
// backup baixado, ate numa VPS nova.
func (e *cli) runBackup(args []string) error {
	sub, args := subcommand(args)
	fs, socket := e.newFlags("backup " + sub)
	keyFile := fs.String("key", "", "restore/open: arquivo com a chave privada (AGE-SECRET-KEY-...)")
	to := fs.String("to", "", "open: pasta onde extrair")
	days := fs.Int("days", 0, "schedule: retencao em dias (padrao 30)")
	yes := fs.Bool("yes", false, "restore/key: nao pede confirmacao")
	pos, err := e.parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	switch sub {
	case "status", "now", "files", "restore", "provider", "login", "logout", "key", "schedule", "volumes", "recover":
	case "open":
		return e.backupOpen(pos, *keyFile, *to)
	default:
		return groupError("backup", sub)
	}
	c, err := e.connect(*socket)
	if err != nil {
		return err
	}
	defer c.Close()
	ctx := context.Background()

	switch sub {
	case "status":
		st, err := c.RefreshBackup(ctx)
		if err != nil {
			return err
		}
		e.printBackupStatus(st)
	case "provider":
		if len(pos) != 1 {
			return errors.New("uso: cais backup provider google|onedrive")
		}
		if err := c.SetBackupProvider(ctx, pos[0]); err != nil {
			return err
		}
		st, _ := c.RefreshBackup(ctx)
		e.printBackupStatus(st)
	case "login":
		return e.backupLogin(ctx, c)
	case "logout":
		st, _ := c.RefreshBackup(ctx)
		if err := c.DisconnectDrive(ctx); err != nil {
			return err
		}
		fmt.Fprintln(e.out, backup.ProviderName(st.Provider)+" desconectado (os backups que ja estao la ficam).")
	case "key":
		return e.backupKey(ctx, c, *yes)
	case "schedule":
		if len(pos) != 1 {
			return errors.New("uso: cais backup schedule HH:MM|off [-days 30]")
		}
		at := pos[0]
		if at == "off" {
			at = ""
		}
		if err := c.SetBackupSchedule(ctx, at, *days); err != nil {
			return err
		}
		st, _ := c.RefreshBackup(ctx)
		e.printBackupStatus(st)
	case "now":
		return e.backupNow(c)
	case "files":
		return e.backupFiles(ctx, c)
	case "volumes":
		return e.backupVolumes(ctx, c, pos)
	case "recover":
		return e.backupRecover(ctx, c, pos, *keyFile, *yes)
	case "restore":
		return e.backupRestore(ctx, c, pos, *keyFile, *yes)
	}
	return nil
}

// backupKey gera a chave do backup e mostra a privada uma vez.
func (e *cli) backupKey(ctx context.Context, c daemonAPI, yes bool) error {
	st, err := c.RefreshBackup(ctx)
	if err != nil {
		return err
	}
	if st.Recipient != "" && !yes {
		if err := e.confirmName(false, "trocar", "Ja existe uma chave. Os backups antigos continuam abrindo so com a chave privada antiga."); err != nil {
			return err
		}
	}
	priv, err := c.NewBackupKey(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintln(e.out, "Chave privada do backup (guarde num gerenciador de senhas; ela NAO fica na VPS e sem ela nenhum backup abre):")
	fmt.Fprintln(e.out)
	fmt.Fprintln(e.out, priv)
	fmt.Fprintln(e.out)
	return nil
}

// backupNow faz um backup agora, mostrando o andamento.
func (e *cli) backupNow(c daemonAPI) error {
	var run core.BackupRun
	err := e.withBackupSteps(c, func(ctx context.Context) (err error) {
		run, err = c.RunBackup(ctx)
		return err
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(e.out, "Backup %s no %s (%s, %d databases)", run.File, backup.ProviderName(run.Provider), databases.HumanSize(run.Size), run.Databases)
	if run.Volumes > 0 {
		fmt.Fprintf(e.out, "; volumes de %d apps (%d arquivos, %s; %s novos)", run.Volumes, run.VolumeFiles, databases.HumanSize(run.VolumeSize), databases.HumanSize(run.Sent))
	}
	if run.Removed > 0 {
		fmt.Fprintf(e.out, "; %d backups velhos apagados", run.Removed)
	}
	fmt.Fprintln(e.out, ".")
	return nil
}

// withBackupSteps roda a acao mostrando os passos que o daemon publica.
func (e *cli) withBackupSteps(c daemonAPI, action func(context.Context) error) error {
	ctx := context.Background()
	states, unsubscribe, err := c.Subscribe(ctx)
	if err != nil {
		return err
	}
	printed := make(chan struct{})
	go func() {
		defer close(printed)
		last := ""
		for st := range states {
			if s := st.Backup.Step; s != last {
				last = s
				if s != "" {
					fmt.Fprintln(e.out, "  .. "+s)
				}
			}
		}
	}()
	err = action(ctx)
	unsubscribe()
	<-printed
	return err
}

// backupVolumes lista os volumes ou poe e tira um do backup.
func (e *cli) backupVolumes(ctx context.Context, c daemonAPI, pos []string) error {
	if len(pos) != 0 && (len(pos) != 2 || pos[0] != "on" && pos[0] != "off") {
		return errors.New("uso: cais backup volumes [on|off <volume>]")
	}
	if len(pos) == 2 {
		if err := c.SetBackupVolume(ctx, pos[1], pos[0] == "on"); err != nil {
			return err
		}
	}
	list, err := c.BackupVolumes(ctx)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(e.out, "Nenhum app com volume, e o Garage nao subiu.")
		return nil
	}
	w := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "APP\tVOLUME\tARQUIVOS\tTAMANHO\tBACKUP")
	for _, v := range list {
		on, size := "entra", databases.HumanSize(v.Size)
		if !v.On {
			on = "fora"
		}
		if v.Error != "" {
			size = "? (" + v.Error + ")"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", v.Set, v.Name, v.Files, size, on)
	}
	return w.Flush()
}

// backupRecover lista os backups da conta ou recupera a VPS inteira de um.
func (e *cli) backupRecover(ctx context.Context, c daemonAPI, pos []string, keyFile string, yes bool) error {
	if len(pos) > 2 {
		return errors.New("uso: cais backup recover [<backup> [<pasta>]] -key <arquivo>")
	}
	if len(pos) == 0 {
		res, err := c.RecoverBackup(ctx, core.RecoverRequest{})
		if err != nil {
			return err
		}
		if len(res.Sources) == 0 {
			fmt.Fprintln(e.out, "Nenhum backup do cais nesta conta.")
			return nil
		}
		for _, s := range res.Sources {
			fmt.Fprintln(e.out, s.Folder)
			for i, f := range s.Files {
				if i == 5 {
					fmt.Fprintf(e.out, "  ... e mais %d\n", len(s.Files)-i)
					break
				}
				fmt.Fprintf(e.out, "  %s  %s\n", f.Name, databases.HumanSize(f.Size))
			}
		}
		fmt.Fprintln(e.out, "\nRecupere com: cais backup recover <backup> -key <arquivo com a chave privada>")
		return nil
	}
	identity, err := e.readKey(keyFile)
	if err != nil {
		return err
	}
	req := core.RecoverRequest{File: pos[0], Identity: identity}
	if len(pos) == 2 {
		req.Folder = pos[1]
	}
	if !yes {
		if err := e.confirmName(false, "recuperar", "Monta nesta VPS tudo o que o backup tem: estado do cais, infra, bancos, buckets, volumes e o deploy de cada app. "+
			"Se a VPS antiga ainda esta no ar, as duas vao rodar os mesmos apps (filas, robos e e-mails em dobro)."); err != nil {
			return err
		}
	}
	var res core.RecoverResult
	err = e.withBackupSteps(c, func(ctx context.Context) (err error) {
		res, err = c.RecoverBackup(ctx, req)
		return err
	})
	if err != nil {
		return fmt.Errorf("%w\n(rodar de novo, com o mesmo backup, continua de onde parou)", err)
	}
	fmt.Fprintf(e.out, "\n%d itens recuperados.\n", len(res.Restored))
	fmt.Fprintln(e.out, "Falta o que nao e do cais: apontar o DNS dos dominios pra esta VPS e a seguranca dela (cais host harden).")
	if len(res.Errors) == 0 {
		return nil
	}
	for _, m := range res.Errors {
		fmt.Fprintln(e.out, "  !! "+m)
	}
	if res.Retry {
		return errors.New("a recuperacao ficou incompleta: rode de novo com o mesmo backup pra tentar so o que falta")
	}
	return errors.New("os dados voltaram, mas ha apps sem deploy")
}

// backupFiles lista os backups no destino.
func (e *cli) backupFiles(ctx context.Context, c daemonAPI) error {
	files, err := c.BackupFiles(ctx)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		st, _ := c.RefreshBackup(ctx)
		fmt.Fprintf(e.out, "Nenhum backup no %s ainda. Faca um com: cais backup now\n", backup.ProviderName(st.Provider))
		return nil
	}
	w := tabwriter.NewWriter(e.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "BACKUP\tTAMANHO\tCRIADO")
	for _, f := range files {
		fmt.Fprintf(w, "%s\t%s\t%s\n", f.Name, databases.HumanSize(f.Size), f.Created.Local().Format("02/01/2006 15:04"))
	}
	w.Flush()
	return nil
}

// backupRestore lista o conteudo de um backup ou restaura databases dele.
func (e *cli) backupRestore(ctx context.Context, c daemonAPI, pos []string, keyFile string, yes bool) error {
	if len(pos) < 1 {
		return errors.New("uso: cais backup restore <backup> -key <arquivo> [engine/database | volumes/app ...]")
	}
	identity, err := e.readKey(keyFile)
	if err != nil {
		return err
	}
	req := core.RestoreRequest{File: pos[0], Identity: identity, Items: pos[1:]}
	if len(req.Items) > 0 && !yes {
		if err := e.confirmName(false, "restaurar", "Restaurar apaga o conteudo atual de "+strings.Join(req.Items, ", ")+
			" (as conexoes do banco caem, o app dos volumes reinicia) e poe o do backup no lugar."); err != nil {
			return err
		}
	}
	var res core.RestoreResult
	if err := e.withBackupSteps(c, func(ctx context.Context) (err error) {
		res, err = c.RestoreBackup(ctx, req)
		return err
	}); err != nil {
		return err
	}
	if len(req.Items) == 0 {
		fmt.Fprintln(e.out, "O backup tem: "+strings.Join(res.Available, ", "))
		fmt.Fprintln(e.out, "Restaure com: cais backup restore "+req.File+" -key <arquivo> <item> ...")
		return nil
	}
	fmt.Fprintln(e.out, "Restaurado: "+strings.Join(res.Restored, ", "))
	return nil
}

func (e *cli) printBackupStatus(st core.BackupStatus) {
	yes := func(ok bool, s string) string {
		if ok {
			return s
		}
		return "falta"
	}
	name := backup.ProviderName(st.Provider)
	fmt.Fprintf(e.out, "Destino:       %s (cais backup provider google|onedrive)\n", name)
	fmt.Fprintf(e.out, "Conta:         %s\n", yes(st.Email != "", st.Email))
	fmt.Fprintf(e.out, "Chave:         %s\n", yes(st.Recipient != "", st.Recipient))
	when := "desligado (so manual)"
	if st.Time != "" {
		when = "todo dia as " + st.Time
	}
	fmt.Fprintf(e.out, "Horario:       %s, retencao de %d dias\n", when, st.RetentionDays)
	fmt.Fprintf(e.out, "Entra:         os databases, os buckets, os volumes dos apps e o estado do cais\n")
	if len(st.SkipVolumes) > 0 {
		fmt.Fprintf(e.out, "Fora:          %s (cais backup volumes)\n", strings.Join(st.SkipVolumes, ", "))
	}
	if !st.Next.IsZero() {
		retry := ""
		if st.Retry {
			retry = " (nova tentativa: o ultimo nao chegou no " + name + ")"
		}
		fmt.Fprintf(e.out, "Proximo:       %s%s\n", st.Next.Local().Format("02/01/2006 15:04"), retry)
	}
	if l := st.Last; l != nil {
		state := "ok"
		if !l.OK() {
			state = "com erro: " + l.Error
			if l.Error == "" {
				state = "sem " + strings.Join(l.Errors, "; ")
			}
		}
		fmt.Fprintf(e.out, "Ultimo:        %s, %s (%s) %s\n", l.At.Local().Format("02/01/2006 15:04"), l.File, databases.HumanSize(l.Size), state)
	}
}

// backupLogin mostra o codigo e espera a pessoa liberar no navegador.
func (e *cli) backupLogin(ctx context.Context, c interface {
	StartDriveLogin(context.Context) (core.DriveLogin, error)
	CancelDriveLogin(context.Context) error
	Subscribe(context.Context) (<-chan core.State, func(), error)
}) error {
	states, stop, err := c.Subscribe(ctx)
	if err != nil {
		return err
	}
	defer stop()
	login, err := c.StartDriveLogin(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(e.out, "Abra %s em qualquer aparelho e digite o codigo:\n\n    %s\n\nAguardando (expira as %s)...\n", login.URL, login.Code, login.Expires.Local().Format("15:04"))
	seen := false
	for st := range states {
		b := st.Backup
		if b.Login != nil && b.Login.Code == login.Code {
			seen = true
			continue
		}
		if !seen {
			continue
		}
		if b.LoginError != "" {
			return errors.New(b.LoginError)
		}
		if b.Email != "" {
			fmt.Fprintf(e.out, "%s conectado: %s\n", backup.ProviderName(b.Provider), b.Email)
			return nil
		}
	}
	return errors.New("conexao com o daemon caiu antes do login terminar")
}

// readKey le a chave privada do arquivo, ou do terminal sem eco.
func (e *cli) readKey(file string) (string, error) {
	if file == "" {
		return e.readSecret("Chave privada do backup (AGE-SECRET-KEY-...): ")
	}
	data, err := os.ReadFile(file)
	return strings.TrimSpace(string(data)), err
}

// backupOpen extrai um backup baixado numa pasta, sem o daemon: serve pra
// olhar um dump ou recuperar o estado do cais numa VPS nova.
func (e *cli) backupOpen(pos []string, keyFile, to string) error {
	if len(pos) != 1 || to == "" {
		return errors.New("uso: cais backup open <arquivo .tar.gz.age> -key <arquivo> -to <pasta>")
	}
	identity, err := e.readKey(keyFile)
	if err != nil {
		return err
	}
	f, err := os.Open(pos[0])
	if err != nil {
		return err
	}
	defer f.Close()
	r, err := backup.NewReader(f, identity)
	if err != nil {
		return err
	}
	defer r.Close()
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(to) // nada do arquivo escreve fora da pasta
	if err != nil {
		return err
	}
	defer root.Close()
	n, err := backup.Extract(r, root, nil)
	if err != nil {
		return err
	}
	if err := e.openVolumes(filepath.Dir(pos[0]), to, identity); err != nil {
		return err
	}
	fmt.Fprintf(e.out, "%d arquivos extraidos em %s (em %s).\n", n, to, time.Now().Format("15:04:05"))
	fmt.Fprintln(e.out, "Dumps: postgres/<db>.sql e mysql/<db>.sql. Estado do cais: state/etc (config) e state/data (/var/lib/cais).")
	return nil
}

// openVolumes monta os volumes de um backup extraido em to, com os pacotes
// (dados-*) que estao em from. Sem todos, diz quais baixar.
func (e *cli) openVolumes(from, to, identity string) error {
	files, _ := filepath.Glob(filepath.Join(to, "volumes", "*.json"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		m := &backup.Manifest{}
		if err := json.Unmarshal(data, m); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		set, _ := strings.CutSuffix(filepath.Base(f), ".json")
		var miss []string
		for _, p := range m.Packs {
			if _, err := os.Stat(filepath.Join(from, filepath.Base(p))); err != nil {
				miss = append(miss, p)
			}
		}
		if len(miss) > 0 {
			fmt.Fprintf(e.out, "Volumes de %s: baixe da mesma pasta da nuvem, pra junto do backup, e rode de novo: %s\n", set, strings.Join(miss, ", "))
			continue
		}
		dirs := map[string]string{}
		for i, v := range m.Volumes {
			if v.Name != filepath.Base(v.Name) || v.Name == ".." || v.Name == "." {
				return fmt.Errorf("%s: volume %d com nome invalido", f, i)
			}
			dirs[v.Name] = filepath.Join(to, "volumes", set, v.Name)
			if err := os.MkdirAll(dirs[v.Name], 0o700); err != nil {
				return err
			}
		}
		if err := backup.Restore(context.Background(), m, dirs, identity, os.Geteuid() == 0, func(_ context.Context, p string) (io.ReadCloser, error) {
			return os.Open(filepath.Join(from, p))
		}); err != nil {
			return fmt.Errorf("volumes de %s: %w", set, err)
		}
		fmt.Fprintf(e.out, "Volumes de %s em %s\n", set, filepath.Join(to, "volumes", set))
	}
	return nil
}

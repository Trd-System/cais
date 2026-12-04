package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/trdSystemDev/cais/internal/config"
)

// restoreCore e o core com o database loja ja criado no cais.
func restoreCore(t *testing.T) (*Core, *fakeImport) {
	t.Helper()
	c, f := importCore(t)
	if _, err := c.CreateDatabase(context.Background(), DatabaseRequest{Engine: "postgres", Name: "loja"}); err != nil {
		t.Fatal(err)
	}
	f.sql = nil
	return c, f
}

func gz(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	w.Write([]byte(s))
	w.Close()
	return b.Bytes()
}

func TestRestoreDump(t *testing.T) {
	custom := "PGDMP\x01\x0f\x00 resto do dump custom"
	cases := []struct {
		name, format, restored, cmd string
		in                          []byte
	}{
		{"custom", "custom", custom, "pg_restore", []byte(custom)},
		{"custom com gzip", "custom (gzip)", custom, "pg_restore", gz(t, custom)},
		{"sql", "sql", "CREATE TABLE clientes (id int);\n", "psql", []byte("CREATE TABLE clientes (id int);\n")},
		{"sql com gzip", "sql (gzip)", "CREATE TABLE x (id int);\n", "psql", gz(t, "CREATE TABLE x (id int);\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, f := restoreCore(t)
			var cmd string
			stream := f.stream
			c.deps.ExecStream = func(ctx context.Context, ct string, in io.Reader, out io.Writer, args ...string) error {
				cmd = strings.Join(args, " ")
				return stream(ctx, ct, in, out, args...)
			}
			res, err := c.RestoreDump(context.Background(), DumpRestoreRequest{Engine: "postgres", Name: "loja"}, bytes.NewReader(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if res.Format != tc.format || res.Bytes != int64(len(tc.in)) || res.Name != "loja" {
				t.Errorf("res %+v", res)
			}
			if f.restored != tc.restored {
				t.Errorf("restore recebeu %q", f.restored)
			}
			if !strings.HasPrefix(cmd, tc.cmd) || !strings.Contains(cmd, "-d loja") {
				t.Errorf("comando %q", cmd)
			}
			if tc.cmd == "pg_restore" && !strings.Contains(cmd, "--no-owner") {
				t.Errorf("custom sem --no-owner: %q", cmd)
			}
			all := strings.Join(f.sql, "\n")
			// apaga, recria com a senha guardada e passa tudo pro usuario do app
			_, pw, _ := c.dbCredentials("postgres", "loja")
			if !strings.Contains(all, `DROP DATABASE IF EXISTS "loja" WITH (FORCE)`) || !strings.Contains(all, pw) ||
				!strings.Contains(all, "-d loja: DO $$") {
				t.Errorf("SQL:\n%s", all)
			}
			if st, _ := c.Snapshot(context.Background()); st.Import != nil {
				t.Errorf("andamento ficou no estado: %+v", st.Import)
			}
		})
	}
}

// o que da pra saber antes nao apaga nada
func TestRestoreDumpRecusaAntesDeApagar(t *testing.T) {
	tar := make([]byte, 600)
	copy(tar[257:], "ustar")
	cases := []struct {
		name, engine, db, want string
		in                     []byte
	}{
		{"vazio", "postgres", "loja", "vazio", nil},
		{"gzip vazio", "postgres", "loja", "vazio", gz(t, "")},
		{"tar", "postgres", "loja", "formato tar", tar},
		{"custom no mysql", "mysql", "blog", "dump do Postgres", []byte("PGDMP\x01")},
		{"database fora do cais", "postgres", "outro", "nao existe no cais", []byte("SELECT 1;")},
		{"nome invalido", "postgres", "Loja; DROP", "", []byte("SELECT 1;")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, f := restoreCore(t)
			if tc.engine == "mysql" {
				if err := c.changeConfig(func(cfg *config.Config) { cfg.Stacks = append(cfg.Stacks, "mysql") }); err != nil {
					t.Fatal(err)
				}
				if _, err := c.CreateDatabase(context.Background(), DatabaseRequest{Engine: "mysql", Name: "blog"}); err != nil {
					t.Fatal(err)
				}
				f.sql = nil
			}
			_, err := c.RestoreDump(context.Background(), DumpRestoreRequest{Engine: tc.engine, Name: tc.db}, bytes.NewReader(tc.in))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v", err)
			}
			if len(f.sql) > 0 {
				t.Errorf("mexeu no banco:\n%s", strings.Join(f.sql, "\n"))
			}
		})
	}
}

// restore que falha diz o porque e, pro SQL com dono da origem, o que fazer
func TestRestoreDumpFalha(t *testing.T) {
	c, f := restoreCore(t)
	f.failRestore = errors.New(`psql:<stdin>:40: ERROR:  role "nwb_user" does not exist`)
	_, err := c.RestoreDump(context.Background(), DumpRestoreRequest{Engine: "postgres", Name: "loja"},
		strings.NewReader("ALTER TABLE x OWNER TO nwb_user;\n"))
	if err == nil || !strings.Contains(err.Error(), "gravando no database loja") || !strings.Contains(err.Error(), "--no-owner --no-privileges") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(strings.Join(f.sql, "\n"), "-d loja: DO $$") {
		t.Error("passou o dono depois de um restore que falhou")
	}
}

// MySQL: o DEFINER da origem sai no caminho e nao ha passagem de dono
func TestRestoreDumpMySQL(t *testing.T) {
	c, f := restoreCore(t)
	if err := c.changeConfig(func(cfg *config.Config) { cfg.Stacks = append(cfg.Stacks, "mysql") }); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateDatabase(context.Background(), DatabaseRequest{Engine: "mysql", Name: "blog"}); err != nil {
		t.Fatal(err)
	}
	f.sql = nil
	if _, err := c.RestoreDump(context.Background(), DumpRestoreRequest{Engine: "mysql", Name: "blog"}, bytes.NewReader(gz(t, mysqlDump))); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.restored, "DEFINER=") || !strings.Contains(f.restored, "INSERT INTO `produtos`") {
		t.Errorf("restore recebeu:\n%s", f.restored)
	}
	if strings.Contains(strings.Join(f.sql, "\n"), "OWNER TO") {
		t.Error("passagem de dono do Postgres rodou no MySQL")
	}
}

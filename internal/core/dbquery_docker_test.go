package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/docker"
)

// Consultas da IA contra bancos de verdade, com as imagens das stacks do
// cais: leitura, escrita, NULL, o corte de linhas e o que e recusado
// (estrutura no SQL e escrita pelo database_query).
//
//	CAIS_DOCKER_TEST=1 go test ./internal/core -run Docker -v
func TestConsultaNoBancoDocker(t *testing.T) {
	if os.Getenv("CAIS_DOCKER_TEST") != "1" {
		t.Skip("precisa de docker: CAIS_DOCKER_TEST=1 go test ./internal/core -run Docker")
	}
	ctx := context.Background()
	suffix := randomSuffix(t)
	pg, my := "cais-test-qpg-"+suffix, "cais-test-qmy-"+suffix
	secrets := t.TempDir()
	os.Chmod(secrets, 0o755)
	rootPw := filepath.Join(secrets, "mysql_root_password")
	if err := os.WriteFile(rootPw, []byte("RootPw1234567890abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", "-v", pg, my).Run() })
	run(t, "run", "-d", "--name", pg, "-e", "POSTGRES_PASSWORD=x", stackImage(t, "postgres"))
	run(t, "run", "-d", "--name", my, "-e", "MYSQL_ROOT_PASSWORD_FILE=/run/secrets/mysql_root_password",
		"-v", rootPw+":/run/secrets/mysql_root_password:ro", stackImage(t, "mysql"))
	waitReady(t, pg, "pg_isready", "-h", "127.0.0.1", "-U", "postgres")
	waitReady(t, my, "sh", "-c", `mysql -h127.0.0.1 -uroot -p"$(cat /run/secrets/mysql_root_password)" -e "SELECT 1"`)

	root := t.TempDir()
	names := map[string]string{"postgres": pg, "mysql": my}
	c := New(Deps{
		CheckDocker: okStatus,
		ConfigPath:  filepath.Join(root, "config.yaml"),
		SecretsDir:  filepath.Join(root, "secrets"),
		AppsDir:     filepath.Join(root, "apps"),
		ExecInput: func(ctx context.Context, ct string, in []byte, args ...string) (string, error) {
			return docker.ExecInput(ctx, names[ct], in, args...)
		},
	})
	cfg := config.Default()
	cfg.Email, cfg.Stacks = "a@exemplo.com.br", []string{"postgres", "mysql"}
	if err := c.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	q := func(t *testing.T, engine, sql string, write bool, maxRows int) (QueryResult, error) {
		t.Helper()
		return c.QueryDatabase(ctx, QueryRequest{Engine: engine, Database: "loja", SQL: sql, Write: write, MaxRows: maxRows})
	}
	must := func(t *testing.T, engine, sql string, write bool, maxRows int) QueryResult {
		t.Helper()
		res, err := q(t, engine, sql, write, maxRows)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return res
	}
	val := func(p *string) string {
		if p == nil {
			return "<null>"
		}
		return *p
	}

	for _, engine := range []string{"postgres", "mysql"} {
		t.Run(engine, func(t *testing.T) {
			if _, err := c.CreateDatabase(ctx, DatabaseRequest{Engine: engine, Name: "loja"}); err != nil {
				t.Fatal(err)
			}
			// a tabela vem da "migracao do app": o usuario do app cria
			_, pw, _ := c.dbCredentials(engine, "loja")
			ddl := "CREATE TABLE pedidos (id int PRIMARY KEY, status varchar(20), obs text);"
			if engine == "postgres" {
				sqlIn(t, pg, ddl, "psql", "-v", "ON_ERROR_STOP=1", "-q", "postgres://loja:"+pw+"@127.0.0.1/loja")
			} else {
				sqlIn(t, my, ddl, "sh", "-c", `MYSQL_PWD="$1" exec mysql -h127.0.0.1 -uloja loja`, "sh", pw)
			}

			res := must(t, engine, "INSERT INTO pedidos (id, status, obs) VALUES (1, 'aberto', NULL), (2, 'pago', 'a;b\n<c>'), (3, 'NULL', '')", true, 0)
			if res.Affected == nil || *res.Affected != 3 {
				t.Errorf("insert: %+v", res)
			}
			res = must(t, engine, "-- todos\nSELECT id, status, obs FROM pedidos ORDER BY id;", false, 0)
			got := []string{strings.Join(res.Columns, ",")}
			for _, r := range res.Rows {
				got = append(got, val(r[0])+"|"+val(r[1])+"|"+val(r[2]))
			}
			if want := "id,status,obs 1|aberto|<null> 2|pago|a;b\n<c> 3|NULL|"; strings.Join(got, " ") != want {
				t.Errorf("select:\n%q\nquer\n%q", strings.Join(got, " "), want)
			}
			res = must(t, engine, "SELECT id FROM pedidos ORDER BY id", false, 2)
			if len(res.Rows) != 2 || !res.Truncated {
				t.Errorf("corte: %+v", res)
			}
			res = must(t, engine, "UPDATE pedidos SET status = 'pago' WHERE id <= 2", true, 0)
			if res.Affected == nil || *res.Affected != 2 && !(engine == "mysql" && *res.Affected == 1) {
				t.Errorf("update: %+v", res)
			}
			res = must(t, engine, "DELETE FROM pedidos WHERE id = 3", true, 0)
			if res.Affected == nil || *res.Affected != 1 {
				t.Errorf("delete: %+v", res)
			}
			if engine == "postgres" {
				res = must(t, engine, "INSERT INTO pedidos VALUES (9, 'x', NULL) RETURNING id, status", true, 0)
				if res.Affected == nil || *res.Affected != 1 || len(res.Rows) != 1 || val(res.Rows[0][1]) != "x" {
					t.Errorf("returning: %+v", res)
				}
				// pelo database_query, escrita escondida num WITH: o cursor
				// (e a transacao so de leitura) barram
				if _, err := q(t, engine, "WITH d AS (DELETE FROM pedidos RETURNING id) SELECT * FROM d", false, 0); err == nil ||
					!strings.Contains(err.Error(), "recusou") {
					t.Errorf("delete no WITH pelo query: %v", err)
				}
			} else {
				res = must(t, engine, "SHOW TABLES", false, 0)
				if len(res.Rows) != 1 || val(res.Rows[0][0]) != "pedidos" {
					t.Errorf("show tables: %+v", res)
				}
			}
			// erro do banco: so a mensagem
			if _, err := q(t, engine, "SELECT * FROM nao_existe", false, 0); err == nil || !strings.Contains(err.Error(), "recusou") ||
				!strings.Contains(err.Error(), "nao_existe") || strings.Contains(err.Error(), "docker") {
				t.Errorf("erro: %v", err)
			}
			for _, sql := range []string{"DROP TABLE pedidos", "ALTER TABLE pedidos ADD x int", "SELECT 1; DROP TABLE pedidos"} {
				if _, err := q(t, engine, sql, true, 0); err == nil {
					t.Errorf("%s passou", sql)
				}
			}
			// pelo database_query, escrita nem com funcao: transacao so de leitura
			if engine == "postgres" {
				if _, err := q(t, engine, "SELECT set_config('transaction_read_only', 'off', true)", false, 0); err == nil {
					t.Error("desligou o read only")
				}
			} else if _, err := q(t, engine, "SELECT 1 FROM pedidos FOR UPDATE", false, 0); err == nil {
				t.Error("FOR UPDATE na transacao so de leitura")
			}
			// 1 e 2, e no Postgres o 9 do RETURNING
			want := map[string]string{"postgres": "3", "mysql": "2"}[engine]
			res = must(t, engine, "SELECT count(*) AS n FROM pedidos", false, 0)
			if len(res.Rows) != 1 || val(res.Rows[0][0]) != want {
				t.Errorf("a tabela sumiu? %+v", res)
			}
		})
	}
}

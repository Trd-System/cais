package databases

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Engines suportados: as stacks compartilhadas de mesmo nome.
const (
	Postgres = "postgres"
	MySQL    = "mysql"
)

// Engine e como um app chega numa instancia compartilhada.
type Engine struct {
	Name string
	// Host e o nome do container na rede do banco.
	Host    string
	Port    int
	Network string
	// Container e onde o cais roda os comandos de administracao.
	Container string
}

var engines = map[string]Engine{
	Postgres: {Name: Postgres, Host: "postgres", Port: 5432, Network: "postgres_network", Container: "postgres"},
	MySQL:    {Name: MySQL, Host: "mysql", Port: 3306, Network: "mysql_network", Container: "mysql"},
}

// Get devolve o engine pelo nome.
func Get(name string) (Engine, error) {
	e, ok := engines[name]
	if !ok {
		return Engine{}, fmt.Errorf("banco %q nao suportado (use %s ou %s)", name, Postgres, MySQL)
	}
	return e, nil
}

// Identifier e o nome do database e do usuario de um app: o nome do app
// com _ no lugar de - (valido sem aspas nos dois bancos e nas URLs).
func Identifier(app string) string { return strings.ReplaceAll(app, "-", "_") }

// Exec roda um comando no container mandando input pelo stdin.
type Exec func(ctx context.Context, container string, input []byte, args ...string) (string, error)

// Provision cria (ou acerta) o database e o usuario do app com a senha
// dada. Idempotente: rodar de novo nao apaga nada e reaplica a senha.
// O usuario so acessa o proprio database; os dos outros apps nem conecta.
//
// extensions (so Postgres) sao criadas no database do app como superusuario:
// o usuario do app nao tem permissao pra CREATE EXTENSION.
func Provision(ctx context.Context, exec Exec, e Engine, name string, password []byte, extensions []string) error {
	if err := checkIdentifier(name); err != nil {
		return err
	}
	if err := checkPassword(password); err != nil {
		return err
	}
	if err := CheckExtensions(e.Name, extensions); err != nil {
		return err
	}
	var err error
	switch e.Name {
	case Postgres:
		// socket local do container: o usuario postgres entra sem senha
		_, err = exec(ctx, e.Container, []byte(postgresSQL(name, password, extensions)),
			"psql", "-v", "ON_ERROR_STOP=1", "-q", "-U", "postgres", "-d", "postgres")
	case MySQL:
		// a senha do root e lida do secret dentro do proprio container
		_, err = exec(ctx, e.Container, []byte(mysqlSQL(name, password)),
			"sh", "-c", `MYSQL_PWD="$(cat /run/secrets/mysql_root_password)" exec mysql -uroot`)
	default:
		return fmt.Errorf("banco %q nao suportado", e.Name)
	}
	if err != nil {
		return fmt.Errorf("criando database %s no %s: %w", name, e.Name, err)
	}
	return nil
}

// Drop apaga o database e o usuario dele. No Postgres, as conexoes abertas
// (o app no ar) sao derrubadas. Repetir nao da erro.
func Drop(ctx context.Context, exec Exec, e Engine, name string) error {
	if err := checkIdentifier(name); err != nil {
		return err
	}
	var err error
	switch e.Name {
	case Postgres:
		_, err = exec(ctx, e.Container, []byte(fmt.Sprintf("DROP DATABASE IF EXISTS \"%[1]s\" WITH (FORCE);\nDROP ROLE IF EXISTS \"%[1]s\";\n", name)),
			"psql", "-v", "ON_ERROR_STOP=1", "-q", "-U", "postgres", "-d", "postgres")
	case MySQL:
		_, err = exec(ctx, e.Container, []byte(fmt.Sprintf("DROP DATABASE IF EXISTS `%[1]s`;\nDROP USER IF EXISTS '%[1]s'@'%%';\n", name)),
			"sh", "-c", `MYSQL_PWD="$(cat /run/secrets/mysql_root_password)" exec mysql -uroot`)
	default:
		return fmt.Errorf("banco %q nao suportado", e.Name)
	}
	if err != nil {
		return fmt.Errorf("excluindo o database %s no %s: %w", name, e.Name, err)
	}
	return nil
}

// Sizes devolve o espaco ocupado (bytes) de cada database da instancia.
// No MySQL um database sem tabelas nao aparece (ocupa 0).
func Sizes(ctx context.Context, exec Exec, e Engine) (map[string]int64, error) {
	var out string
	var err error
	switch e.Name {
	case Postgres:
		out, err = exec(ctx, e.Container, []byte("SELECT datname, pg_database_size(datname) FROM pg_database;\n"),
			"psql", "-v", "ON_ERROR_STOP=1", "-q", "-At", "-F", "\t", "-U", "postgres", "-d", "postgres")
	case MySQL:
		out, err = exec(ctx, e.Container, []byte("SELECT table_schema, COALESCE(SUM(data_length + index_length), 0) "+
			"FROM information_schema.tables GROUP BY table_schema;\n"),
			"sh", "-c", `MYSQL_PWD="$(cat /run/secrets/mysql_root_password)" exec mysql -uroot -N -B`)
	default:
		return nil, fmt.Errorf("banco %q nao suportado", e.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("tamanho dos databases do %s: %w", e.Name, err)
	}
	sizes := map[string]int64{}
	for _, line := range strings.Split(out, "\n") {
		name, n, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		if v, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			sizes[name] = v
		}
	}
	return sizes, nil
}

// HumanSize escreve bytes como 12.3 MB.
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// CheckIdentifier confere o nome de um database/usuario.
func CheckIdentifier(name string) error { return checkIdentifier(name) }

func checkIdentifier(name string) error {
	if name == "" || len(name) > 32 {
		return fmt.Errorf("nome de database invalido %q", name)
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
			return fmt.Errorf("nome de database invalido %q", name)
		}
	}
	return nil
}

// a senha entra num literal SQL: so os caracteres que o cais gera
func checkPassword(pw []byte) error {
	if len(pw) < 16 {
		return fmt.Errorf("senha do banco curta demais")
	}
	for _, c := range pw {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return fmt.Errorf("senha do banco com caractere fora de A-Z, a-z, 0-9")
		}
	}
	return nil
}

// Extensions sao as extensoes do Postgres que um app pode pedir. Lista
// fechada: o nome entra no SQL, e cada uma precisa existir na imagem da
// stack postgres (postgis/postgis traz as de PostGIS e as do contrib).
var Extensions = []string{
	"postgis", "postgis_topology", "postgis_raster", "fuzzystrmatch",
	"pg_trgm", "uuid-ossp", "citext", "unaccent", "hstore", "pgcrypto", "btree_gist", "btree_gin",
}

// CheckExtensions recusa extensao fora da lista ou em MySQL.
func CheckExtensions(engine string, exts []string) error {
	if len(exts) == 0 {
		return nil
	}
	if engine != Postgres {
		return fmt.Errorf("extensoes so existem no Postgres")
	}
	for _, x := range exts {
		if !slices.Contains(Extensions, x) {
			return fmt.Errorf("extensao %q nao suportada (use: %s)", x, strings.Join(Extensions, ", "))
		}
	}
	return nil
}

func postgresSQL(name string, password []byte, extensions []string) string {
	// nome, senha e extensoes ja foram conferidos
	var ext strings.Builder
	if len(extensions) > 0 {
		fmt.Fprintf(&ext, "\\connect \"%s\"\n", name)
		for _, x := range extensions {
			fmt.Fprintf(&ext, "CREATE EXTENSION IF NOT EXISTS \"%s\";\n", x)
		}
	}
	return fmt.Sprintf(`DO $$
BEGIN
  IF EXISTS (SELECT FROM pg_roles WHERE rolname = '%[1]s') THEN
    ALTER ROLE "%[1]s" WITH LOGIN PASSWORD '%[2]s';
  ELSE
    CREATE ROLE "%[1]s" WITH LOGIN PASSWORD '%[2]s';
  END IF;
END
$$;
SELECT 'CREATE DATABASE "%[1]s" OWNER "%[1]s"'
  WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '%[1]s')\gexec
ALTER DATABASE "%[1]s" OWNER TO "%[1]s";
REVOKE ALL ON DATABASE "%[1]s" FROM PUBLIC;
GRANT ALL ON DATABASE "%[1]s" TO "%[1]s";
`, name, password) + ext.String()
}

func mysqlSQL(name string, password []byte) string {
	return fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%[1]s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;\n"+
		"CREATE USER IF NOT EXISTS '%[1]s'@'%%' IDENTIFIED BY '%[2]s';\n"+
		"ALTER USER '%[1]s'@'%%' IDENTIFIED BY '%[2]s';\n"+
		"GRANT ALL PRIVILEGES ON `%[1]s`.* TO '%[1]s'@'%%';\n", name, password)
}

// DumpCommand e o comando, dentro do container do banco, que escreve no
// stdout o dump SQL do database (com os donos: no restore o usuario do app
// ja existe, recriado pelo cais).
func DumpCommand(e Engine, name string) ([]string, error) {
	if err := checkIdentifier(name); err != nil {
		return nil, err
	}
	switch e.Name {
	case Postgres:
		return []string{"pg_dump", "-U", "postgres", "--no-password", "-d", name}, nil
	case MySQL:
		// --single-transaction: copia consistente sem travar as tabelas
		// (InnoDB); routines/triggers/events entram junto
		return []string{"sh", "-c", `MYSQL_PWD="$(cat /run/secrets/mysql_root_password)" exec mysqldump -uroot ` +
			`--single-transaction --quick --routines --triggers --events --no-tablespaces --set-gtid-purged=OFF "$1"`, "sh", name}, nil
	}
	return nil, fmt.Errorf("banco %q nao suportado", e.Name)
}

// RestoreCommand e o comando, dentro do container do banco, que le um dump
// do stdin pra dentro do database (que tem que existir, vazio).
func RestoreCommand(e Engine, name string) ([]string, error) {
	if err := checkIdentifier(name); err != nil {
		return nil, err
	}
	switch e.Name {
	case Postgres:
		return []string{"psql", "-v", "ON_ERROR_STOP=1", "-q", "-U", "postgres", "-d", name}, nil
	case MySQL:
		return []string{"sh", "-c", `MYSQL_PWD="$(cat /run/secrets/mysql_root_password)" exec mysql -uroot "$1"`, "sh", name}, nil
	}
	return nil, fmt.Errorf("banco %q nao suportado", e.Name)
}

// PgRestoreCommand e o comando, dentro do container do Postgres, que le do
// stdin um dump no formato custom (pg_dump -Fc) pra dentro do database. Sai
// sem dono e sem GRANT (os papeis da origem nao existem aqui) e numa
// transacao so: um erro desfaz tudo.
func PgRestoreCommand(name string) ([]string, error) {
	if err := checkIdentifier(name); err != nil {
		return nil, err
	}
	return []string{"pg_restore", "-U", "postgres", "-d", name, "--no-owner", "--no-privileges",
		"--exit-on-error", "--single-transaction"}, nil
}

// validDB e um nome de database aceito no console (os do cais seguem o
// Identifier: minusculas, numeros e _).
var validDB = regexp.MustCompile(`^[A-Za-z0-9_]{1,63}$`)

// ConsoleCommand e o cliente interativo do banco dentro do container (psql
// ou mysql), como administrador, no database db (vazio: o padrao).
func ConsoleCommand(engine, db string) ([]string, error) {
	if db != "" && !validDB.MatchString(db) {
		return nil, fmt.Errorf("nome de database invalido: %q", db)
	}
	switch engine {
	case Postgres:
		if db == "" {
			db = "postgres"
		}
		// socket local do container: o usuario postgres entra sem senha
		return []string{"psql", "-U", "postgres", "-d", db}, nil
	case MySQL:
		// a senha do root e lida do secret dentro do proprio container
		args := []string{"sh", "-c", `MYSQL_PWD="$(cat /run/secrets/mysql_root_password)" exec mysql -uroot "$@"`, "sh"}
		if db != "" {
			args = append(args, db)
		}
		return args, nil
	}
	return nil, fmt.Errorf("banco %q nao suportado (use %s ou %s)", engine, Postgres, MySQL)
}

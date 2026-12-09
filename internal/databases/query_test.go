package databases

import (
	"strings"
	"testing"
)

func TestParseStatement(t *testing.T) {
	ok := []struct {
		engine, sql string
		write       bool
		text, kind  string
	}{
		{Postgres, "select * from pedidos where id = 1;", false, "select * from pedidos where id = 1", "SELECT"},
		{Postgres, "-- os ultimos\nSELECT id,\n  nome /* o nome */ FROM clientes\nORDER BY id DESC LIMIT 5;;", false,
			"SELECT id, nome FROM clientes ORDER BY id DESC LIMIT 5", "SELECT"},
		{Postgres, "SELECT 'a;b', \"x;y\", $$c;d$$, $t$e;\\f$t$, E'g\\';h'", false, `SELECT 'a;b', "x;y", $$c;d$$, $t$e;\f$t$, E'g\';h'`, "SELECT"},
		{Postgres, "WITH x AS (SELECT 1) SELECT * FROM x", false, "WITH x AS (SELECT 1) SELECT * FROM x", "WITH"},
		{Postgres, "EXPLAIN SELECT 1", false, "EXPLAIN SELECT 1", "EXPLAIN"},
		{Postgres, "UPDATE pedidos SET status = 'pago' WHERE id = 3", true, "UPDATE pedidos SET status = 'pago' WHERE id = 3", "UPDATE"},
		{Postgres, "INSERT INTO t (a) VALUES ('x\ny') RETURNING id", true, "INSERT INTO t (a) VALUES ('x\ny') RETURNING id", "INSERT"},
		{Postgres, "WITH v AS (DELETE FROM t WHERE a < 3 RETURNING *) INSERT INTO arq SELECT * FROM v", true,
			"WITH v AS (DELETE FROM t WHERE a < 3 RETURNING *) INSERT INTO arq SELECT * FROM v", "WITH"},
		{MySQL, "SHOW TABLES", false, "SHOW TABLES", "SHOW"},
		{MySQL, "# comentario\nSELECT 'a\\';b', \"c;d\", `e;f` -- fim", false, "SELECT 'a\\';b', \"c;d\", `e;f`", "SELECT"},
		{MySQL, "SELECT 3--1", false, "SELECT 3--1", "SELECT"},
		{MySQL, "REPLACE INTO t VALUES (1)", true, "REPLACE INTO t VALUES (1)", "REPLACE"},
		{MySQL, "DELETE FROM t WHERE id = 2", true, "DELETE FROM t WHERE id = 2", "DELETE"},
	}
	for _, c := range ok {
		st, err := ParseStatement(c.engine, c.sql, c.write)
		if err != nil || st.Text != c.text || st.Kind != c.kind {
			t.Errorf("%s %q: %+v %v\nquer %q", c.engine, c.sql, st, err, c.text)
		}
	}

	bad := []struct {
		engine, sql string
		write       bool
		want        string
	}{
		{Postgres, "", false, "vazio"},
		{Postgres, "-- so comentario", false, "vazio"},
		{Postgres, "DROP TABLE pedidos", true, "nao e permitido"},
		{Postgres, "ALTER TABLE t ADD c int", true, "nao e permitido"},
		{Postgres, "TRUNCATE t", true, "nao e permitido"},
		{Postgres, "CREATE TABLE x (a int)", false, "nao e permitido"},
		{Postgres, "GRANT ALL ON t TO x", true, "nao e permitido"},
		{Postgres, "DO $$ BEGIN EXECUTE 'DROP TABLE t'; END $$", true, "nao e permitido"},
		{Postgres, "COPY t TO PROGRAM 'ls'", false, "nao e permitido"},
		{Postgres, "SET ROLE postgres", false, "nao e permitido"},
		{Postgres, "SELECT 1; DROP TABLE t", false, "uma instrucao"},
		{Postgres, "UPDATE t SET a = 1; DELETE FROM t", true, "uma instrucao"},
		{Postgres, "SELECT 1 \\! rm -rf /", false, "barra invertida"},
		{Postgres, "\\! ls", false, "barra invertida"},
		{Postgres, "SELECT * INTO copia FROM t", false, "INTO"},
		{Postgres, "WITH x AS (SELECT 1) SELECT * INTO copia FROM x", true, "INTO"},
		{Postgres, "SELECT 'sem fechar", false, "sem fechar"},
		{Postgres, "SELECT $x$ sem fechar", false, "sem fechar"},
		{Postgres, "SELECT 1 /* /* */", false, "sem fechar"},
		{Postgres, "DELETE FROM t", false, "use database_execute"},
		{Postgres, "SELECT 1", true, "use database_query"},
		{Postgres, "SHOW search_path", false, "nao e permitido"},
		{MySQL, "SELECT 1 /*! ; DROP TABLE t */", false, "/*!"},
		{MySQL, "SELECT 1 INTO OUTFILE '/tmp/x'", false, "INTO"},
		{MySQL, "system ls", false, "nao e permitido"},
		{MySQL, "SELECT 1\n\\! ls", false, "barra invertida"},
		{MySQL, "LOAD DATA INFILE 'x' INTO TABLE t", true, "nao e permitido"},
		{"oracle", "SELECT 1", false, "nao suportado"},
	}
	for _, c := range bad {
		_, err := ParseStatement(c.engine, c.sql, c.write)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %q: %v, quer erro com %q", c.engine, c.sql, err, c.want)
		}
	}
}

func TestParseQueryOutput(t *testing.T) {
	out, err := ParseQueryOutput(Postgres, "a,b,c\n1,\"x,y\",\\N\n2,,\"l1\nl2\"", false)
	if err != nil || strings.Join(out.Columns, "|") != "a|b|c" || len(out.Rows) != 2 || *out.Rows[0][1] != "x,y" ||
		out.Rows[0][2] != nil || *out.Rows[1][1] != "" || *out.Rows[1][2] != "l1\nl2" || out.Affected != nil {
		t.Errorf("select: %+v %v", out, err)
	}
	out, err = ParseQueryOutput(Postgres, "UPDATE 3", true)
	if err != nil || out.Affected == nil || *out.Affected != 3 || out.Columns != nil {
		t.Errorf("update: %+v %v", out, err)
	}
	out, err = ParseQueryOutput(Postgres, "id\n7\nINSERT 0 1", true)
	if err != nil || out.Affected == nil || *out.Affected != 1 || len(out.Rows) != 1 || *out.Rows[0][0] != "7" {
		t.Errorf("insert returning: %+v %v", out, err)
	}

	xml := `<?xml version="1.0"?>

<resultset statement="SELECT 1" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <row>
	<field name="a">1</field>
	<field name="n" xsi:nil="true" />
	<field name="s">NULL</field>
	<field name="m">l1
&lt;x&gt;</field>
  </row>
  <row>
	<field name="a">2</field>
	<field name="n">x</field>
	<field name="s"></field>
	<field name="m">y</field>
  </row>
</resultset>
`
	out, err = ParseQueryOutput(MySQL, xml, false)
	if err != nil || strings.Join(out.Columns, "|") != "a|n|s|m" || len(out.Rows) != 2 || out.Rows[0][1] != nil ||
		*out.Rows[0][2] != "NULL" || *out.Rows[0][3] != "l1\n<x>" || *out.Rows[1][2] != "" {
		t.Errorf("mysql select: %+v %v", out, err)
	}
	out, err = ParseQueryOutput(MySQL, `<?xml version="1.0"?>
<resultset statement="SELECT ROW_COUNT() AS cais_affected" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <row>
	<field name="cais_affected">2</field>
  </row>
</resultset>`, true)
	if err != nil || out.Affected == nil || *out.Affected != 2 || out.Columns != nil {
		t.Errorf("mysql update: %+v %v", out, err)
	}
}

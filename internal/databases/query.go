package databases

import (
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Consultas pela IA (MCP): uma instrucao por vez, so dados. Leitura
// (SELECT e afins) roda numa transacao so de leitura; escrita e INSERT,
// UPDATE ou DELETE. Estrutura (CREATE, ALTER, DROP, TRUNCATE, GRANT...),
// varias instrucoes juntas e os comandos do psql e do mysql (\! e afins)
// sao recusados antes de chegar no banco. A conexao e com o usuario do app,
// que so enxerga o proprio database.

// Statement e uma instrucao SQL aceita: o texto numa linha so, sem os
// comentarios, e o tipo (a primeira palavra, em maiusculas).
type Statement struct {
	Text string
	Kind string
}

// MaxQueryRows e o maximo de linhas que uma consulta devolve.
const MaxQueryRows = 1000

var (
	readKinds = map[string]bool{"SELECT": true, "WITH": true, "VALUES": true, "TABLE": true, "EXPLAIN": true}
	// so no MySQL: SHOW TABLES, DESCRIBE tabela
	mysqlReadKinds = map[string]bool{"SHOW": true, "DESCRIBE": true, "DESC": true}
	writeKinds     = map[string]bool{"INSERT": true, "UPDATE": true, "DELETE": true, "WITH": true}
	// so no MySQL: REPLACE INTO (insere ou troca pela chave)
	mysqlWriteKinds = map[string]bool{"REPLACE": true}
)

// ParseStatement confere o SQL: uma instrucao so, do tipo permitido (write:
// INSERT, UPDATE ou DELETE; senao, leitura). Devolve o texto normalizado,
// numa linha so (os clientes do banco nao veem comandos neles).
func ParseStatement(engine, sql string, write bool) (Statement, error) {
	if engine != Postgres && engine != MySQL {
		return Statement{}, fmt.Errorf("banco %q nao suportado (use %s ou %s)", engine, Postgres, MySQL)
	}
	toks, err := lexSQL(engine, sql)
	if err != nil {
		return Statement{}, err
	}
	// ; no fim (um ou mais) pode; no meio, sao duas instrucoes
	for len(toks) > 0 && toks[len(toks)-1].text == ";" {
		toks = toks[:len(toks)-1]
	}
	if len(toks) == 0 {
		return Statement{}, errors.New("SQL vazio")
	}
	for _, t := range toks {
		if t.text == ";" {
			return Statement{}, errors.New("uma instrucao por vez: mande cada uma numa chamada")
		}
	}
	kind := strings.ToUpper(toks[0].text)
	if toks[0].kind != tokWord {
		kind = ""
	}
	isRead := readKinds[kind] || engine == MySQL && mysqlReadKinds[kind]
	isWrite := writeKinds[kind] || engine == MySQL && mysqlWriteKinds[kind]
	allowed, other := isRead, "database_execute (INSERT, UPDATE, DELETE)"
	if write {
		allowed, other = isWrite, "database_query (SELECT)"
	}
	switch {
	case allowed:
	case isRead || isWrite:
		return Statement{}, fmt.Errorf("%s aqui nao: use %s", kind, other)
	default:
		return Statement{}, fmt.Errorf("%s nao e permitido: so dados (SELECT, INSERT, UPDATE, DELETE); "+
			"estrutura (CREATE, ALTER, DROP, TRUNCATE, GRANT...) fica com a migracao do app ou com o usuario", cmpOr(kind, "isso"))
	}
	// SELECT ... INTO cria tabela no Postgres (e grava arquivo no MySQL):
	// INTO so depois de INSERT (ou REPLACE)
	for i, t := range toks {
		if t.kind != tokWord || !strings.EqualFold(t.text, "INTO") {
			continue
		}
		prev := ""
		if i > 0 {
			prev = strings.ToUpper(toks[i-1].text)
		}
		if prev != "INSERT" && prev != "REPLACE" {
			return Statement{}, errors.New("SELECT ... INTO nao: cria tabela ou arquivo (use INSERT INTO ... SELECT)")
		}
	}
	var b strings.Builder
	for i, t := range toks {
		if i > 0 && t.space {
			b.WriteByte(' ')
		}
		b.WriteString(t.text)
	}
	return Statement{Text: b.String(), Kind: kind}, nil
}

type tokKind int

const (
	tokWord  tokKind = iota // palavra ou identificador sem aspas
	tokQuote                // string ou identificador com aspas
	tokOther                // pontuacao, numero, operador
)

type token struct {
	text  string
	kind  tokKind
	space bool // havia espaco (ou comentario) antes
}

var dollarTag = regexp.MustCompile(`^\$([A-Za-z_][A-Za-z0-9_]*)?\$`)

// lexSQL separa o SQL em tokens como o psql e o mysql leem: strings,
// identificadores com aspas, $tag$ do Postgres e comentarios (que somem).
// Barra invertida fora de string e recusada: e comando do cliente (\! roda
// shell no container).
func lexSQL(engine, s string) ([]token, error) {
	var toks []token
	space := false
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			space = true
			i++
			continue
		case strings.HasPrefix(s[i:], "--") && (engine == Postgres || i+2 >= len(s) || strings.ContainsRune(" \t\r\n", rune(s[i+2]))),
			c == '#' && engine == MySQL:
			if j := strings.IndexByte(s[i:], '\n'); j >= 0 {
				i += j + 1
			} else {
				i = len(s)
			}
			space = true
			continue
		case strings.HasPrefix(s[i:], "/*"):
			j, err := blockComment(engine, s, i)
			if err != nil {
				return nil, err
			}
			i, space = j, true
			continue
		case c == '\\':
			return nil, errors.New("barra invertida fora de string nao: e comando do cliente do banco, nao SQL")
		}
		start := i
		kind := tokOther
		switch {
		case c == '\'' || c == '"' && engine == MySQL:
			// string: '' escapa; E'...' no Postgres e toda string do MySQL
			// tem \ de escape
			backslash := engine == MySQL || len(toks) > 0 && !space && strings.EqualFold(toks[len(toks)-1].text, "E")
			j, err := closeQuote(s, i, c, backslash)
			if err != nil {
				return nil, err
			}
			i, kind = j, tokQuote
		case c == '"' || c == '`' && engine == MySQL:
			j, err := closeQuote(s, i, c, false)
			if err != nil {
				return nil, err
			}
			i, kind = j, tokQuote
		case c == '$' && engine == Postgres && dollarTag.MatchString(s[i:]):
			tag := dollarTag.FindString(s[i:])
			j := strings.Index(s[i+len(tag):], tag)
			if j < 0 {
				return nil, errors.New("string com " + tag + " sem fechar")
			}
			i, kind = i+len(tag)+j+len(tag), tokQuote
		case isWord(c):
			for i < len(s) && (isWord(s[i]) || s[i] >= '0' && s[i] <= '9' || s[i] == '$') {
				i++
			}
			kind = tokWord
		default:
			i++
		}
		// E'...': o E e a string viram um token so
		if kind == tokQuote && len(toks) > 0 && !space && strings.EqualFold(toks[len(toks)-1].text, "E") && toks[len(toks)-1].kind == tokWord {
			last := toks[len(toks)-1]
			toks[len(toks)-1] = token{text: last.text + s[start:i], kind: tokQuote, space: last.space}
		} else {
			toks = append(toks, token{text: s[start:i], kind: kind, space: space})
		}
		space = false
	}
	return toks, nil
}

func isWord(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// closeQuote acha o fim da string ou identificador que abre em s[i] com q
// (q dobrado escapa; com backslash, \ tambem).
func closeQuote(s string, i int, q byte, backslash bool) (int, error) {
	for j := i + 1; j < len(s); j++ {
		switch {
		case backslash && s[j] == '\\':
			j++
		case s[j] == q && j+1 < len(s) && s[j+1] == q:
			j++
		case s[j] == q:
			return j + 1, nil
		}
	}
	return 0, fmt.Errorf("%c sem fechar", q)
}

// blockComment pula o /* */ em s[i] (aninhado no Postgres). /*! */ do
// MySQL e SQL executado: recusado.
func blockComment(engine string, s string, i int) (int, error) {
	if engine == MySQL && strings.HasPrefix(s[i:], "/*!") {
		return 0, errors.New("/*! ... */ nao: no MySQL o conteudo roda como SQL")
	}
	depth := 0
	for j := i; j < len(s)-1; j++ {
		switch {
		case s[j] == '/' && s[j+1] == '*':
			if depth > 0 && engine == MySQL {
				break
			}
			depth++
			j++
		case s[j] == '*' && s[j+1] == '/':
			depth--
			j++
			if depth == 0 {
				return j + 1, nil
			}
		}
	}
	return 0, errors.New("comentario /* sem fechar")
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// QueryCommand e o comando, dentro do container do banco, e o stdin que
// rodam a instrucao como o usuario do app no database name. A senha vai na
// primeira linha do stdin (nunca na linha de comando). Leitura: transacao
// so de leitura e no maximo maxRows+1 linhas (a mais diz que cortou).
func QueryCommand(e Engine, name string, password []byte, st Statement, write bool, maxRows int) ([]string, []byte, error) {
	if err := checkIdentifier(name); err != nil {
		return nil, nil, err
	}
	if err := checkPassword(password); err != nil {
		return nil, nil, err
	}
	var in bytes.Buffer
	in.Write(password)
	in.WriteByte('\n')
	switch e.Name {
	case Postgres:
		opts := "-c statement_timeout=30s -c lock_timeout=10s"
		quiet := "-q"
		switch {
		case write:
			// sem -q: o psql escreve a tag (UPDATE 3) com o numero de linhas
			quiet = ""
			fmt.Fprintf(&in, "%s;\n", st.Text)
		case st.Kind == "EXPLAIN":
			fmt.Fprintf(&in, "BEGIN READ ONLY;\n%s;\nCOMMIT;\n", st.Text)
		default:
			// o cursor so traz as linhas pedidas, sem ler a tabela toda
			fmt.Fprintf(&in, "BEGIN READ ONLY;\nDECLARE cais_q NO SCROLL CURSOR FOR %s;\nFETCH FORWARD %d FROM cais_q;\nCOMMIT;\n", st.Text, maxRows+1)
		}
		args := []string{"sh", "-c", `IFS= read -r PGPASSWORD; export PGPASSWORD PGOPTIONS="$2"; ` +
			`exec psql -X -v ON_ERROR_STOP=1 --csv -P 'null=\N' $3 -U "$1" -d "$1"`, "sh", name, opts, quiet}
		return args, in.Bytes(), nil
	case MySQL:
		if write {
			fmt.Fprintf(&in, "SET SESSION innodb_lock_wait_timeout=10;\n%s;\nSELECT ROW_COUNT() AS cais_affected;\n", st.Text)
		} else {
			fmt.Fprintf(&in, "SET SESSION TRANSACTION READ ONLY;\nSET SESSION max_execution_time=30000;\nSET SESSION sql_select_limit=%d;\n%s;\n", maxRows+1, st.Text)
		}
		args := []string{"sh", "-c", `IFS= read -r MYSQL_PWD; export MYSQL_PWD; exec mysql -u"$1" --xml --default-character-set=utf8mb4 "$1"`, "sh", name}
		return args, in.Bytes(), nil
	}
	return nil, nil, fmt.Errorf("banco %q nao suportado", e.Name)
}

// QueryOutput e a saida de uma instrucao: colunas, linhas (nil e NULL) e,
// na escrita, quantas linhas mudaram.
type QueryOutput struct {
	Columns  []string
	Rows     [][]*string
	Affected *int64
}

var pgTag = regexp.MustCompile(`^(INSERT \d+|UPDATE|DELETE|MERGE|SELECT) (\d+)$`)

// ParseQueryOutput le a saida do psql (--csv, NULL como \N, e a tag no fim
// na escrita) ou do mysql (--xml).
func ParseQueryOutput(engine, out string, write bool) (QueryOutput, error) {
	switch engine {
	case Postgres:
		return parsePostgres(out, write)
	case MySQL:
		return parseMySQL(out, write)
	}
	return QueryOutput{}, fmt.Errorf("banco %q nao suportado", engine)
}

func parsePostgres(out string, write bool) (QueryOutput, error) {
	var res QueryOutput
	r := csv.NewReader(strings.NewReader(out))
	r.FieldsPerRecord = -1
	recs, err := r.ReadAll()
	if err != nil {
		return res, fmt.Errorf("lendo a saida do psql: %w", err)
	}
	if write && len(recs) > 0 {
		if last := recs[len(recs)-1]; len(last) == 1 {
			if m := pgTag.FindStringSubmatch(last[0]); m != nil {
				n, _ := strconv.ParseInt(m[2], 10, 64)
				res.Affected = &n
				recs = recs[:len(recs)-1]
			}
		}
	}
	if len(recs) == 0 {
		return res, nil
	}
	res.Columns = recs[0]
	for _, rec := range recs[1:] {
		row := make([]*string, len(rec))
		for i, v := range rec {
			if v != `\N` {
				row[i] = &v
			}
		}
		res.Rows = append(res.Rows, row)
	}
	return res, nil
}

func parseMySQL(out string, write bool) (QueryOutput, error) {
	var res QueryOutput
	d := xml.NewDecoder(strings.NewReader(out))
	var row []*string
	var cols []string
	var sets [][2]any // colunas e linhas de cada resultset
	var rows [][]*string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return res, fmt.Errorf("lendo a saida do mysql: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "resultset":
				cols, rows = nil, nil
			case "row":
				row = nil
			case "field":
				var f struct {
					Name string `xml:"name,attr"`
					Nil  string `xml:"nil,attr"`
					Text string `xml:",chardata"`
				}
				if err := d.DecodeElement(&f, &t); err != nil {
					return res, fmt.Errorf("lendo a saida do mysql: %w", err)
				}
				if len(rows) == 0 {
					cols = append(cols, f.Name)
				}
				if f.Nil == "true" {
					row = append(row, nil)
				} else {
					v := f.Text
					row = append(row, &v)
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "row":
				rows = append(rows, row)
			case "resultset":
				sets = append(sets, [2]any{cols, rows})
			}
		}
	}
	if write {
		// o ultimo resultset e o ROW_COUNT() que o cais acrescenta
		if n := len(sets); n > 0 {
			last := sets[n-1]
			if c := last[0].([]string); len(c) == 1 && c[0] == "cais_affected" {
				if r := last[1].([][]*string); len(r) == 1 && r[0][0] != nil {
					v, _ := strconv.ParseInt(*r[0][0], 10, 64)
					res.Affected = &v
				}
				sets = sets[:n-1]
			}
		}
	}
	if len(sets) > 0 {
		res.Columns, _ = sets[0][0].([]string)
		res.Rows, _ = sets[0][1].([][]*string)
	}
	return res, nil
}

package buckets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Target e um bucket que o rclone le: um do Garage ou o de outro S3 (a
// origem de uma importacao). A chave e o segredo vao pelo stdin, uma por
// linha.
type Target struct {
	Endpoint string
	Region   string
	Bucket   string
}

// provider e o provedor S3 pro rclone: Cloudflare no R2 (o rclone ajusta o
// que o R2 nao aceita), Other nos demais (Garage, MinIO, AWS...).
func (t Target) provider() string {
	if strings.HasSuffix(strings.ToLower(strings.TrimSuffix(hostOf(t.Endpoint), ".")), ".r2.cloudflarestorage.com") {
		return "Cloudflare"
	}
	return "Other"
}

// hostOf e o host de um endpoint http(s)://host:porta.
func hostOf(endpoint string) string {
	h := endpoint
	if _, rest, ok := strings.Cut(h, "://"); ok {
		h = rest
	}
	h, _, _ = strings.Cut(h, "/")
	if i := strings.LastIndex(h, ":"); i >= 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	return h
}

// GarageTarget e um bucket do Garage, pela rede Network.
func GarageTarget(bucket string) Target {
	return Target{Endpoint: Endpoint, Region: Region, Bucket: bucket}
}

// Target e o bucket da origem.
func (s Source) Target() Target {
	return Target{Endpoint: s.Endpoint, Region: s.Region, Bucket: s.Bucket}
}

// remoteEnv configura o remote r do rclone: $1 e o endpoint, $2 a regiao,
// $P o provedor (o comando poe P=... antes, ver withProvider);
// a chave e o segredo vem do stdin (na linha de comando apareceriam no ps).
const remoteEnv = `IFS= read -r a; IFS= read -r b
export RCLONE_CONFIG_R_TYPE=s3 RCLONE_CONFIG_R_PROVIDER="$P" RCLONE_CONFIG_R_ENDPOINT="$1" RCLONE_CONFIG_R_REGION="$2"
export RCLONE_CONFIG_R_ACCESS_KEY_ID="$a" RCLONE_CONFIG_R_SECRET_ACCESS_KEY="$b" RCLONE_CONFIG=/dev/null
`

// CleanPath confere uma pasta ou um arquivo dentro do bucket: sem a barra
// do comeco, sem . e .. (o rclone sairia do bucket).
func CleanPath(p string) (string, error) {
	p = strings.TrimLeft(strings.TrimSpace(p), "/")
	for _, part := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		if part == "." || part == ".." || (part == "" && p != "") {
			return "", fmt.Errorf("caminho invalido %q: use pasta/subpasta/arquivo, sem . nem .. nem //", p)
		}
	}
	return p, nil
}

// Object e um arquivo (ou, na listagem sem recursive, uma pasta) do bucket.
type Object struct {
	// Key e o caminho completo dentro do bucket; pasta termina com /.
	Key      string    `json:"key"`
	Dir      bool      `json:"dir,omitempty"`
	Size     int64     `json:"size,omitempty"`
	Modified time.Time `json:"modified,omitzero"`
}

// ListCommand e o comando, no container CopyImage (entrypoint sh), que lista
// a pasta dir do bucket: os arquivos e as subpastas, ou com recursive todos
// os arquivos abaixo dela. Para em limit linhas: com limit+1, o chamador
// sabe que havia mais (ver ParseList). Stdin: a chave e o segredo.
func ListCommand(t Target, dir string, recursive bool, limit int) []string {
	flags := ""
	if recursive {
		flags = " --recursive --files-only"
	}
	// o head fecha o pipe no limite e o rclone morre com ele: o erro do
	// rclone so vale se a lista nao chegou no limite
	return []string{"-c", withProvider(t) + remoteEnv + `{ rclone lsf "r:$3"` + flags + ` --format pst --separator '	' --time-format RFC3339 --s3-force-path-style --s3-no-check-bucket; echo $? >/tmp/rc; } | head -n "$4" >/tmp/out
cat /tmp/out
rc=$(cat /tmp/rc 2>/dev/null || echo 1)
if [ "$rc" != 0 ] && [ "$(wc -l </tmp/out)" -lt "$4" ]; then exit "$rc"; fi`,
		"sh", t.Endpoint, t.Region, joinPath(t.Bucket, dir), strconv.Itoa(limit + 1)}
}

// withProvider define $P pro remoteEnv (provider e um valor fixo, nunca o
// que o usuario digitou).
func withProvider(t Target) string { return "P=" + t.provider() + "\n" }

func joinPath(bucket, p string) string {
	if p == "" {
		return bucket
	}
	return bucket + "/" + p
}

// ParseList le a saida do ListCommand: os objetos (com dir na frente da
// chave) e se havia mais que limit.
func ParseList(out, dir string, limit int) ([]Object, bool, error) {
	if dir != "" && !strings.HasSuffix(dir, "/") {
		dir += "/"
	}
	list := []Object{}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) != 3 {
			return nil, false, fmt.Errorf("linha inesperada do rclone: %q", line)
		}
		o := Object{Key: dir + parts[0], Dir: strings.HasSuffix(parts[0], "/")}
		if !o.Dir {
			o.Size, _ = strconv.ParseInt(parts[1], 10, 64)
			o.Modified, _ = time.Parse(time.RFC3339, parts[2])
		}
		list = append(list, o)
	}
	if len(list) > limit {
		return list[:limit], true, nil
	}
	return list, false, nil
}

// ReadCommand e o comando, no container CopyImage (entrypoint sh), que le
// os primeiros max bytes do arquivo key: a primeira linha da saida e o
// lsjson --stat dele, o resto e o conteudo (ver ParseRead). Uma pasta e
// recusada (o rclone cat juntaria todos os arquivos dela). Stdin: a chave e
// o segredo.
func ReadCommand(t Target, key string, max int64) []string {
	return []string{"-c", withProvider(t) + remoteEnv + `st=$(rclone lsjson --stat "r:$3" --s3-force-path-style --s3-no-check-bucket) || exit $?
case "$st" in *'"IsDir":true'*|*'"IsDir": true'*)
  # no S3 a pasta nao existe de verdade: o que nao existe tambem vem como pasta
  if [ -n "$(rclone lsf "r:$3" --s3-force-path-style --s3-no-check-bucket 2>/dev/null | head -n 1)" ]; then echo "$4 e uma pasta, nao um arquivo" >&2
  else echo "$4: object not found" >&2; fi
  exit 2;;
esac
printf '%s' "$st" | tr -d '\n'; echo
exec rclone cat "r:$3" --count "$5" --s3-force-path-style --s3-no-check-bucket`,
		"sh", t.Endpoint, t.Region, joinPath(t.Bucket, key), key, strconv.FormatInt(max+1, 10)}
}

// Stat e o que o rclone diz de um arquivo.
type Stat struct {
	Size     int64     `json:"Size"`
	MimeType string    `json:"MimeType"`
	ModTime  time.Time `json:"ModTime"`
}

// ParseRead le a saida do ReadCommand: o stat e o conteudo (ate max bytes;
// truncated se o arquivo e maior).
func ParseRead(out []byte, max int64) (Stat, []byte, bool, error) {
	head, body, ok := bytes.Cut(out, []byte("\n"))
	var st Stat
	if !ok || json.Unmarshal(head, &st) != nil {
		return Stat{}, nil, false, errors.New("resposta inesperada do rclone ao ler o arquivo")
	}
	if int64(len(body)) > max {
		return st, body[:max], true, nil
	}
	return st, body, st.Size > int64(len(body)), nil
}

var logTime = regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d `)

// CleanLog tira do erro do rclone a data e hora de cada linha, o aviso do
// arquivo de config e as linhas repetidas.
func CleanLog(msg string) string {
	var out []string
	for _, line := range strings.Split(msg, "\n") {
		line = strings.TrimSpace(logTime.ReplaceAllString(strings.TrimSpace(line), ""))
		if line == "" || strings.Contains(line, "Config file") || slices.Contains(out, line) {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

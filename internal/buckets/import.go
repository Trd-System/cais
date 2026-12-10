package buckets

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// CopyImage e a imagem que copia os arquivos de outro S3 pro Garage (rclone).
// Versao fixa: a copia nao muda de comportamento sozinha.
const CopyImage = "rclone/rclone:1.69.1"

// Source e o bucket de origem de uma importacao, lido de
// https://chave:segredo@host[:porta]/bucket[?region=...]. O segredo so vai
// pro rclone pelo stdin, nunca pra log, estado ou erro.
type Source struct {
	// Endpoint e o S3 de origem sem a chave (https://host:porta).
	Endpoint  string
	Host      string
	AccessKey string
	SecretKey string
	Bucket    string
	// Region e a regiao da origem (padrao us-east-1; o MinIO configurado
	// com MINIO_REGION_NAME recusa assinatura de outra).
	Region string
}

// String e a origem sem o segredo: chave@host/bucket.
func (s Source) String() string {
	return s.AccessKey + "@" + strings.TrimPrefix(strings.TrimPrefix(s.Endpoint, "https://"), "http://") + "/" + s.Bucket
}

const sourceExample = "https://chave:segredo@host:9000/bucket (ou http://; regiao: ?region=sa-east-1)"

// ParseSource le o endereco do bucket de origem. Segredo com / + = copiado
// do painel quase nunca vem codificado: a chave e o segredo sao o que vem
// antes do ultimo @.
func ParseSource(raw string) (Source, error) { return parseRemote(raw, "origem") }

// ParseDestination le o endereco do bucket de destino de uma exportacao,
// no mesmo formato da origem.
func ParseDestination(raw string) (Source, error) { return parseRemote(raw, "destino") }

// parseRemote le https://chave:segredo@host[:porta]/bucket[?region=...];
// what (origem ou destino) entra nas mensagens.
func parseRemote(raw, what string) (Source, error) {
	raw = strings.TrimSpace(raw)
	scheme, rest, ok := strings.Cut(raw, "://")
	at := strings.LastIndex(rest, "@")
	if !ok || at < 0 {
		return Source{}, fmt.Errorf("endereco de %s invalido: use %s", what, sourceExample)
	}
	scheme = strings.ToLower(scheme)
	if scheme != "http" && scheme != "https" {
		return Source{}, fmt.Errorf("o endereco de %s tem que comecar com http:// ou https://: %s", what, sourceExample)
	}
	cred, addr := rest[:at], rest[at+1:]
	u, err := url.Parse(scheme + "://" + addr)
	if err != nil || u.Host == "" {
		// o erro do url.Parse repete o endereco: sem o segredo, mas confuso
		return Source{}, fmt.Errorf("endereco de %s invalido: use %s", what, sourceExample)
	}
	s := Source{Host: u.Hostname(), Region: u.Query().Get("region")}
	s.AccessKey, s.SecretKey, _ = strings.Cut(cred, ":")
	if k, err := url.PathUnescape(s.AccessKey); err == nil {
		s.AccessKey = k
	}
	if k, err := url.PathUnescape(s.SecretKey); err == nil {
		s.SecretKey = k
	}
	s.Bucket = strings.Trim(u.Path, "/")
	switch {
	case s.AccessKey == "" || s.SecretKey == "":
		return Source{}, fmt.Errorf("falta a chave ou o segredo de %s: %s", what, sourceExample)
	case s.Bucket == "" || strings.Contains(s.Bucket, "/"):
		return Source{}, fmt.Errorf("falta o bucket no fim do endereco (so o nome, sem pasta): %s", sourceExample)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n <= 0 || n > 65535 {
			return Source{}, fmt.Errorf("porta invalida %q no endereco de %s", p, what)
		}
	}
	switch strings.ToLower(s.Host) {
	case "localhost", "127.0.0.1", "::1":
		return Source{}, fmt.Errorf("a copia roda num container, onde %s e o proprio container: "+
			"use o nome do container de %s (ex: http://meu-minio:9000) ou o endereco publico", s.Host, what)
	}
	s.Endpoint = scheme + "://" + u.Host
	if s.Region == "" {
		s.Region = "us-east-1"
	}
	return s, nil
}

// CopyCommand e o comando, no container CopyImage (entrypoint sh), que copia
// todos os arquivos do bucket from pro bucket to (importacao: de outro S3
// pro Garage; exportacao: do Garage pra outro S3). So copia: nada e apagado
// no destino, e o arquivo que ja esta igual la (tamanho e data) e pulado.
// O stdin tem que trazer, uma por linha: a chave e o segredo de from e a
// chave e o segredo de to (na linha de comando apareceriam no ps). O log
// sai em JSON no stdout, uma linha por evento (ver ParseCopyLog).
func CopyCommand(from, to Target) []string {
	return []string{"-c", `IFS= read -r a; IFS= read -r b; IFS= read -r c; IFS= read -r d
export RCLONE_CONFIG=/dev/null
export RCLONE_CONFIG_SRC_TYPE=s3 RCLONE_CONFIG_SRC_PROVIDER="$7" RCLONE_CONFIG_SRC_ENDPOINT="$1" RCLONE_CONFIG_SRC_REGION="$2"
export RCLONE_CONFIG_SRC_ACCESS_KEY_ID="$a" RCLONE_CONFIG_SRC_SECRET_ACCESS_KEY="$b"
export RCLONE_CONFIG_DST_TYPE=s3 RCLONE_CONFIG_DST_PROVIDER="$8" RCLONE_CONFIG_DST_ENDPOINT="$4" RCLONE_CONFIG_DST_REGION="$5"
export RCLONE_CONFIG_DST_ACCESS_KEY_ID="$c" RCLONE_CONFIG_DST_SECRET_ACCESS_KEY="$d"
exec rclone copy "src:$3" "dst:$6" --s3-force-path-style --s3-no-check-bucket --transfers 8 --retries 3 \
  --use-json-log --stats 1s --stats-log-level NOTICE --log-level NOTICE 2>&1`,
		"sh", from.Endpoint, from.Region, from.Bucket, to.Endpoint, to.Region, to.Bucket, from.provider(), to.provider()}
}

// CleanCommand apaga os arquivos que a copia ja gravou no bucket do Garage
// (importacao que falhou: o bucket e excluido depois, e o Garage so exclui
// bucket vazio). Stdin: a chave e o segredo do bucket, uma por linha.
func CleanCommand(bucket string) []string {
	return []string{"-c", `IFS= read -r c; IFS= read -r d
export RCLONE_CONFIG_DST_TYPE=s3 RCLONE_CONFIG_DST_PROVIDER=Other RCLONE_CONFIG_DST_ENDPOINT="$1" RCLONE_CONFIG_DST_REGION="$2"
export RCLONE_CONFIG_DST_ACCESS_KEY_ID="$c" RCLONE_CONFIG_DST_SECRET_ACCESS_KEY="$d"
exec rclone delete "dst:$3" --s3-force-path-style --s3-no-check-bucket 2>&1`,
		"sh", Endpoint, Region, bucket}
}

// CopyLog e uma linha do log em JSON do rclone: o andamento (Stats) ou um
// aviso/erro (Level e Msg).
type CopyLog struct {
	Level string     `json:"level"`
	Msg   string     `json:"msg"`
	Stats *CopyStats `json:"stats"`
}

// CopyStats e o andamento da copia: bytes e arquivos ja copiados.
type CopyStats struct {
	Bytes     int64 `json:"bytes"`
	Transfers int64 `json:"transfers"`
}

// ParseCopyLog le uma linha do log do rclone; ok e false pra linha que nao
// e JSON (o rclone ou o sh escrevendo antes do log comecar).
func ParseCopyLog(line string) (CopyLog, bool) {
	var l CopyLog
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &l); err != nil {
		return CopyLog{}, false
	}
	return l, true
}

// SourceIsLocalName diz se o host da origem e um nome sem ponto (o nome de
// um container desta VPS, ex: sinalronda-storage-1): ai a copia entra nas
// redes dele pra alcancar.
func SourceIsLocalName(host string) bool {
	return net.ParseIP(host) == nil && !strings.Contains(host, ".")
}

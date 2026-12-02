package buckets

import (
	"strings"
	"testing"
)

func TestParseSource(t *testing.T) {
	cases := []struct {
		raw, want, endpoint, region, secret string
	}{
		// segredo com / + @ : sem codificar: a chave e o segredo sao o que vem antes do ultimo @
		{"http://origem:x_y)kQ9}3/@Z7t@sinalronda-storage-1:9000/sinalronda?region=sa-east-1",
			"origem@sinalronda-storage-1:9000/sinalronda", "http://sinalronda-storage-1:9000", "sa-east-1", "x_y)kQ9}3/@Z7t"},
		{"https://AKIA:abc%2Fdef@s3.exemplo.com.br/fotos/", "AKIA@s3.exemplo.com.br/fotos", "https://s3.exemplo.com.br", "us-east-1", "abc/def"},
	}
	for _, c := range cases {
		s, err := ParseSource(c.raw)
		if err != nil {
			t.Errorf("%s: %v", c.raw, err)
			continue
		}
		if s.String() != c.want || s.Endpoint != c.endpoint || s.Region != c.region || s.SecretKey != c.secret {
			t.Errorf("%s: %+v", c.raw, s)
		}
		if strings.Contains(s.String(), c.secret) {
			t.Errorf("o segredo aparece em %q", s.String())
		}
	}
	for _, raw := range []string{
		"minio:9000/fotos", "ftp://a:b@h/fotos", "http://a@h/fotos", "http://a:b@h/", "http://a:b@h/fotos/pasta",
		"http://a:b@localhost:9000/fotos", "http://a:b@h:99999/fotos",
	} {
		s, err := ParseSource(raw)
		if err == nil {
			t.Errorf("%s: aceitou %+v", raw, s)
		} else if strings.Contains(err.Error(), ":b@") {
			t.Errorf("%s: o segredo aparece no erro %q", raw, err)
		}
	}
}

func TestCopyCommandSemSegredo(t *testing.T) {
	s, err := ParseSource("http://chave:segredo-da-origem@minio:9000/fotos")
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(append(CopyCommand(s, "fotos-novo"), CleanCommand("fotos-novo")...), " ")
	if strings.Contains(args, "segredo-da-origem") || strings.Contains(args, "chave") {
		t.Errorf("chave ou segredo na linha de comando: %s", args)
	}
	for _, want := range []string{"http://minio:9000", "fotos", Endpoint, "fotos-novo", "rclone copy", "--use-json-log"} {
		if !strings.Contains(args, want) {
			t.Errorf("falta %q em %s", want, args)
		}
	}
}

func TestParseCopyLog(t *testing.T) {
	l, ok := ParseCopyLog(`{"level":"notice","msg":"...","stats":{"bytes":1048576,"transfers":12,"totalBytes":2097152},"time":"2026-12-02T20:00:00Z"}`)
	if !ok || l.Stats == nil || l.Stats.Bytes != 1048576 || l.Stats.Transfers != 12 {
		t.Errorf("stats: %+v %v", l, ok)
	}
	l, ok = ParseCopyLog(`{"level":"error","msg":"Failed to copy: AccessDenied"}`)
	if !ok || l.Level != "error" || l.Stats != nil {
		t.Errorf("erro: %+v", l)
	}
	if _, ok := ParseCopyLog("Unable to find image locally"); ok {
		t.Error("leu linha que nao e JSON")
	}
	if !SourceIsLocalName("sinalronda-storage-1") || SourceIsLocalName("s3.exemplo.com.br") || SourceIsLocalName("10.0.0.5") {
		t.Error("SourceIsLocalName")
	}
}

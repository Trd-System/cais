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
	args := strings.Join(append(CopyCommand(s.Target(), GarageTarget("fotos-novo")), CleanCommand("fotos-novo")...), " ")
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

func TestCleanPath(t *testing.T) {
	for in, want := range map[string]string{"": "", "/uploads/2024/": "uploads/2024/", " a/b.txt ": "a/b.txt"} {
		if got, err := CleanPath(in); err != nil || got != want {
			t.Errorf("CleanPath(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"../outro", "a/../../b", "a//b", "./a"} {
		if _, err := CleanPath(in); err == nil {
			t.Errorf("CleanPath(%q) aceitou", in)
		}
	}
}

func TestParseList(t *testing.T) {
	out := "fotos/\t-1\t2000-01-01T00:00:00Z\nlogo.png\t2048\t2024-05-01T10:00:00Z\nleia.txt\t12\t2024-05-02T10:00:00Z\n"
	list, truncated, err := ParseList(out, "site", 2)
	if err != nil || !truncated || len(list) != 2 {
		t.Fatalf("%+v %v %v", list, truncated, err)
	}
	if list[0].Key != "site/fotos/" || !list[0].Dir || list[0].Size != 0 || !list[0].Modified.IsZero() {
		t.Errorf("pasta: %+v", list[0])
	}
	if list[1].Key != "site/logo.png" || list[1].Size != 2048 || list[1].Modified.Year() != 2024 {
		t.Errorf("arquivo: %+v", list[1])
	}
	if list, truncated, err := ParseList("", "", 100); err != nil || truncated || list == nil || len(list) != 0 {
		t.Errorf("vazio: %+v %v %v", list, truncated, err)
	}
}

func TestParseRead(t *testing.T) {
	out := []byte(`{"Path":"a.txt","Name":"a.txt","Size":10,"MimeType":"text/plain","ModTime":"2024-05-01T10:00:00Z","IsDir":false}` + "\nola\nmundo!")
	st, body, truncated, err := ParseRead(out, 5)
	if err != nil || st.Size != 10 || st.MimeType != "text/plain" || string(body) != "ola\nm" || !truncated {
		t.Errorf("%+v %q %v %v", st, body, truncated, err)
	}
	if _, body, truncated, _ := ParseRead(out, 100); string(body) != "ola\nmundo!" || truncated {
		t.Errorf("inteiro: %q %v", body, truncated)
	}
	if _, _, _, err := ParseRead([]byte("lixo"), 5); err == nil {
		t.Error("aceitou saida sem stat")
	}
}

// a chave e o segredo nunca vao na linha de comando
func TestComandosSemSegredo(t *testing.T) {
	src, err := ParseSource("https://chave:s3gredo@s3.antigo.com.br/fotos")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{ListCommand(src.Target(), "a", true, 10), ReadCommand(src.Target(), "a/b.txt", 10)} {
		if all := strings.Join(args, " "); strings.Contains(all, "s3gredo") || strings.Contains(all, "chave") {
			t.Errorf("segredo na linha de comando: %s", all)
		}
	}
	if args := ListCommand(GarageTarget("loja"), "fotos", false, 10); args[len(args)-2] != "loja/fotos" || args[len(args)-1] != "11" {
		t.Errorf("args: %v", args)
	}
}

func TestCleanLog(t *testing.T) {
	msg := "2026/12/10 14:34:32 NOTICE: Failed to lsf: directory not found\n2026/12/10 14:34:32 NOTICE: Config file \"/config/rclone/rclone.conf\" not found - using defaults\n" +
		"2026/12/10 14:34:32 NOTICE: Failed to lsf: directory not found\nERROR : : error listing"
	if got := CleanLog(msg); got != "NOTICE: Failed to lsf: directory not found\nERROR : : error listing" {
		t.Errorf("%q", got)
	}
}

func TestProvedor(t *testing.T) {
	for endpoint, want := range map[string]string{
		"https://abc123.r2.cloudflarestorage.com":        "Cloudflare",
		"https://abc123.eu.r2.cloudflarestorage.com:443": "Cloudflare",
		"https://s3.sa-east-1.amazonaws.com":             "Other",
		"http://garage:3900":                             "Other",
		"https://r2.cloudflarestorage.com.exemplo.com":   "Other",
	} {
		if got := (Target{Endpoint: endpoint}).provider(); got != want {
			t.Errorf("%s: %s", endpoint, got)
		}
	}
	if _, err := ParseDestination("https://abc.r2.cloudflarestorage.com/x"); err == nil || !strings.Contains(err.Error(), "de destino") {
		t.Errorf("erro: %v", err)
	}
}

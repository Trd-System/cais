package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// o cais update no Windows: o install.ps1 do release troca o cais.exe,
// inclusive com ele aberto, e um SHA-256 errado nao troca nada
func TestWindowsInstall(t *testing.T) {
	script, err := os.ReadFile("../../install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	build := func(v string) []byte {
		f := filepath.Join(t.TempDir(), "cais.exe")
		if out, err := exec.Command("go", "build", "-ldflags", "-X main.version="+v, "-o", f, ".").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	name := "cais-windows-" + runtime.GOARCH + ".exe"
	bins := map[string][]byte{"/latest/download": build("v9.9.9"), "/download/v9.9.8": build("v9.9.8")}
	bins["/download/v6.6.6"] = bins["/latest/download"]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dir, file := path.Split(r.URL.Path)
		bin := bins[strings.TrimSuffix(dir, "/")]
		switch {
		case bin == nil:
			w.WriteHeader(http.StatusNotFound)
		case file == "install.ps1":
			w.Write(script)
		case file == name:
			w.Write(bin)
		case file == "SHA256SUMS":
			sum := sha256.Sum256(bin)
			if strings.Contains(dir, "v6.6.6") {
				sum[0]++
			}
			w.Write([]byte(hex.EncodeToString(sum[:]) + "  " + name + "\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("CAIS_RELEASE_URL", srv.URL)

	dir := filepath.Join(t.TempDir(), "pasta com espaco")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "cais.exe")
	install := func(want, has string) {
		t.Helper()
		var out bytes.Buffer
		if err := runInstallClient(want, dir, &out, &out); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		if v, _ := exec.Command(exe, "version").Output(); !strings.Contains(string(v), has) {
			t.Fatalf("versao %q, esperada %s\n%s", v, has, out.String())
		}
	}
	install("", "v9.9.9")

	// com o cais.exe aberto: um MCP de pe
	tmp := t.TempDir()
	open := exec.Command(exe, "mcp", "--remotes")
	open.Env = append(os.Environ(), "CAIS_REMOTES="+filepath.Join(tmp, "remotes.yaml"))
	if err := os.WriteFile(filepath.Join(tmp, "remotes.yaml"), []byte("remotes:\n  - name: prod\n    target: cais@127.0.0.1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdin, err := open.StdinPipe() // o MCP roda ate a entrada fechar
	if err != nil {
		t.Fatal(err)
	}
	if err := open.Start(); err != nil {
		t.Fatal(err)
	}
	install("v9.9.8", "v9.9.8")
	if old, _ := filepath.Glob(filepath.Join(dir, "cais.exe.old-*")); len(old) != 1 {
		t.Errorf("o cais.exe nao estava aberto na troca: %v", old)
	}
	stdin.Close()
	open.Wait()

	var out bytes.Buffer
	if err := runInstallClient("v6.6.6", dir, &out, &out); err == nil || !strings.Contains(out.String(), "SHA-256") {
		t.Errorf("SHA-256 errado: %v\n%s", err, out.String())
	}
	if v, _ := exec.Command(exe, "version").Output(); !strings.Contains(string(v), "v9.9.8") {
		t.Errorf("a falha trocou o binario: %q", v)
	}
}

// a lista de VPS grava e volta
func TestWindowsRemotes(t *testing.T) {
	t.Setenv("CAIS_REMOTES", filepath.Join(t.TempDir(), "cais", "remotes.yaml"))
	tc := newTestCLI(nil)
	tc.ssh = func([]string, io.Reader, io.Writer, io.Writer) error { return errors.New("sem VPS no teste") }
	if code := tc.run([]string{"remote", "add", "prod", "cais@127.0.0.1"}); code != 0 {
		t.Fatalf("remote add: %d", code)
	}
	if code := tc.run([]string{"remote", "remove", "prod"}); code != 0 {
		t.Fatalf("remote remove: %d", code)
	}
}

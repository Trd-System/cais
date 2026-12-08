package backup

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Extract grava em root as entradas do backup que want aceita (nil: todas),
// com as permissoes: nada sai da pasta. Devolve quantos arquivos.
func Extract(r *Reader, root *os.Root, want func(name string) bool) (int, error) {
	n := 0
	for {
		h, err := r.Next()
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		if want != nil && !want(h.Name) {
			continue
		}
		name := filepath.FromSlash(strings.TrimSuffix(h.Name, "/"))
		mode := os.FileMode(h.Mode) & 0o777
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, mode|0o700); err != nil {
				return n, err
			}
		case tar.TypeReg:
			if dir := filepath.Dir(name); dir != "." {
				if err := root.MkdirAll(dir, 0o700); err != nil {
					return n, err
				}
			}
			out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode|0o200)
			if err != nil {
				return n, err
			}
			_, err = io.Copy(out, r)
			if err = errors.Join(err, out.Close()); err != nil {
				return n, err
			}
			if err := root.Chmod(name, mode); err != nil {
				return n, err
			}
			n++
		}
	}
}

// ManifestName e o conjunto de uma entrada volumes/<conjunto>.json.
func ManifestName(entry string) (string, bool) {
	dir, file := path.Split(entry)
	set, ok := strings.CutSuffix(file, ".json")
	return set, ok && dir == "volumes/" && set != ""
}

type target struct {
	root *os.Root
	path string
}

// Restore monta os volumes do manifesto em pastas vazias (dirs: nome do
// volume -> pasta). fetch entrega cada pacote, um por vez, e quem chama
// fecha. Cada conteudo e conferido pelo SHA-256. owners repoe dono e grupo
// (so o root pode).
func Restore(ctx context.Context, m *Manifest, dirs map[string]string, identity string, owners bool, fetch func(ctx context.Context, pack string) (io.ReadCloser, error)) error {
	roots := map[string]*os.Root{}
	defer func() {
		for _, r := range roots {
			r.Close()
		}
	}()
	need := make([]map[string][]target, len(m.Packs))
	for _, v := range m.Volumes {
		root, err := os.OpenRoot(dirs[v.Name])
		if err != nil {
			return fmt.Errorf("volume %s: %w", v.Name, err)
		}
		roots[v.Name] = root
		for _, e := range v.Entries {
			p := string(e.Path)
			switch {
			case e.Type == TypeDir:
				err = root.MkdirAll(p, 0o700)
			case e.Type == TypeLink:
				err = root.Symlink(string(e.Link), p)
			case e.Size == 0:
				var f *os.File
				if f, err = root.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
					err = f.Close()
				}
			case e.Pack < 0 || e.Pack >= len(m.Packs):
				err = errors.New("manifesto sem o pacote do arquivo")
			default:
				if need[e.Pack] == nil {
					need[e.Pack] = map[string][]target{}
				}
				need[e.Pack][e.Hash] = append(need[e.Pack][e.Hash], target{root, p})
			}
			if err != nil {
				return fmt.Errorf("volume %s: %s: %w", v.Name, p, err)
			}
		}
	}
	for i, pack := range m.Packs {
		if len(need[i]) == 0 {
			continue
		}
		if !IsPack(pack) {
			return fmt.Errorf("manifesto com pacote invalido %q", pack)
		}
		if err := restorePack(ctx, pack, need[i], identity, fetch); err != nil {
			return fmt.Errorf("pacote %s: %w", pack, err)
		}
	}
	// dono, permissao e data no fim, o conteudo antes da pasta: gravar numa
	// pasta muda a data dela, e uma so de leitura nao deixaria gravar
	for _, v := range m.Volumes {
		root := roots[v.Name]
		for _, e := range slices.Backward(v.Entries) {
			p := string(e.Path)
			var err error
			if owners {
				err = root.Lchown(p, e.UID, e.GID)
			}
			if err == nil && e.Type != TypeLink {
				t := time.Unix(0, e.MTime)
				err = errors.Join(root.Chmod(p, fileMode(e.Mode)), root.Chtimes(p, t, t))
			}
			if err != nil {
				return fmt.Errorf("volume %s: %s: %w", v.Name, p, err)
			}
		}
	}
	return nil
}

func restorePack(ctx context.Context, pack string, need map[string][]target, identity string, fetch func(context.Context, string) (io.ReadCloser, error)) error {
	rc, err := fetch(ctx, pack)
	if err != nil {
		return err
	}
	defer rc.Close()
	r, err := NewReader(rc, identity)
	if err != nil {
		return err
	}
	defer r.Close()
	for len(need) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		ts := need[h.Name]
		if len(ts) == 0 {
			continue
		}
		ok, err := writeBlob(ts[0], r, h.Name)
		if err != nil {
			return err
		}
		if !ok {
			continue // copia que pegou o arquivo mudando; a boa vem depois
		}
		for _, t := range ts[1:] {
			if err := copyBlob(ts[0], t); err != nil {
				return err
			}
		}
		delete(need, h.Name)
	}
	if len(need) > 0 {
		return fmt.Errorf("faltam %d arquivos (pacote incompleto ou corrompido)", len(need))
	}
	return nil
}

func writeBlob(t target, r io.Reader, hash string) (bool, error) {
	f, err := t.root.OpenFile(t.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), r)
	if err = errors.Join(err, f.Close()); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == hash, nil
}

func copyBlob(from, to target) error {
	in, err := from.root.Open(from.path)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := to.root.OpenFile(to.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

package backup

import (
	"encoding/json"
	"io/fs"
	"os"
	"slices"
	"time"
	"unicode/utf8"
)

// Name e um nome de arquivo do Linux: bytes quaisquer, nem sempre UTF-8. No
// JSON, o que nao e UTF-8 vai em base64 ({"b": ...}) pra nao se perder.
type Name string

type rawName struct {
	B []byte `json:"b"`
}

func (n Name) MarshalJSON() ([]byte, error) {
	if utf8.ValidString(string(n)) {
		return json.Marshal(string(n))
	}
	return json.Marshal(rawName{[]byte(n)})
}

func (n *Name) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '{' {
		var r rawName
		err := json.Unmarshal(data, &r)
		*n = Name(r.B)
		return err
	}
	return json.Unmarshal(data, (*string)(n))
}

// Tipos de Entry.
const (
	TypeFile = ""
	TypeDir  = "d"
	TypeLink = "l"
)

// Entry e um arquivo, pasta ou symlink de um volume.
type Entry struct {
	Path  Name   `json:"p"`
	Type  string `json:"t,omitempty"`
	Mode  uint32 `json:"m,omitempty"` // permissoes do Unix (07777)
	UID   int    `json:"u,omitempty"`
	GID   int    `json:"g,omitempty"`
	MTime int64  `json:"mt,omitempty"` // ns
	Size  int64  `json:"s,omitempty"`
	// Hash e o SHA-256 do conteudo e Pack o pacote onde ele esta (indice em
	// Manifest.Packs). Arquivo vazio nao tem nenhum dos dois.
	Hash string `json:"h,omitempty"`
	Pack int    `json:"k,omitempty"`
	Link Name   `json:"l,omitempty"`
	// Ino, CTime e Seen (quando foi lido) so servem pro proximo backup
	// saber, sem reler, que o arquivo nao mudou.
	Ino   uint64 `json:"i,omitempty"`
	CTime int64  `json:"c,omitempty"`
	Seen  int64  `json:"n,omitempty"`
}

// Volume e o conteudo de um volume do docker. A primeira entrada (".") e a
// propria raiz.
type Volume struct {
	Name    string            `json:"name"`
	Labels  map[string]string `json:"labels,omitempty"`
	Entries []Entry           `json:"entries"`
}

// Manifest e a foto de um conjunto de volumes (os de um app, ou os do
// Garage): a arvore de cada um e em que pacote esta cada conteudo.
type Manifest struct {
	Set     string    `json:"set"`
	At      time.Time `json:"at"`
	Volumes []Volume  `json:"volumes"`
	Packs   []string  `json:"packs,omitempty"`
}

// Totals sao os arquivos e os bytes do conjunto.
func (m *Manifest) Totals() (files int, bytes int64) {
	for _, v := range m.Volumes {
		for _, e := range v.Entries {
			if e.Type == TypeFile {
				files++
				bytes += e.Size
			}
		}
	}
	return files, bytes
}

// settled e quanto tempo um arquivo precisa estar parado pra valer o que ja
// se sabe dele. Um arquivo mapeado em memoria (mmap) pode mudar sem mexer na
// data ate o kernel gravar a pagina (uns 30s): perto da ultima mudanca, so
// reler da certeza.
const settled = 10 * time.Minute

// same diz se o arquivo e o mesmo que prev descreve, sem precisar ler.
func (e Entry) same(prev Entry) bool {
	return prev.Type == TypeFile && e.Ino == prev.Ino && e.Size == prev.Size && e.CTime == prev.CTime && e.MTime == prev.MTime &&
		prev.Seen-prev.CTime >= int64(settled)
}

// unixMode sao as permissoes do Unix (07777) de um modo do Go, e fileMode a
// volta.
func unixMode(m fs.FileMode) uint32 {
	out := uint32(m.Perm())
	if m&fs.ModeSetuid != 0 {
		out |= 0o4000
	}
	if m&fs.ModeSetgid != 0 {
		out |= 0o2000
	}
	if m&fs.ModeSticky != 0 {
		out |= 0o1000
	}
	return out
}

func fileMode(m uint32) fs.FileMode {
	out := fs.FileMode(m & 0o777)
	if m&0o4000 != 0 {
		out |= fs.ModeSetuid
	}
	if m&0o2000 != 0 {
		out |= fs.ModeSetgid
	}
	if m&0o1000 != 0 {
		out |= fs.ModeSticky
	}
	return out
}

// walk percorre a arvore em ordem, a pasta antes do conteudo. root impede
// que um symlink trocado no meio (o app esta no ar) leve pra fora do volume.
// O que some durante o caminho e pulado.
func walk(root *os.Root, dir string, fn func(path string, info fs.FileInfo) error) error {
	info, err := root.Lstat(dir)
	if os.IsNotExist(err) && dir != "." {
		return nil
	}
	if err != nil {
		return err
	}
	if err := fn(dir, info); err != nil || !info.IsDir() {
		return err
	}
	f, err := root.Open(dir)
	if os.IsNotExist(err) && dir != "." {
		return nil
	}
	if err != nil {
		return err
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	slices.Sort(names)
	for _, n := range names {
		p := n
		if dir != "." {
			p = dir + "/" + n
		}
		if err := walk(root, p, fn); err != nil {
			return err
		}
	}
	return nil
}

// DirSize soma os arquivos de uma pasta (o tamanho de um volume).
func DirSize(dir string) (files int, bytes int64, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	err = walk(root, ".", func(_ string, info fs.FileInfo) error {
		if info.Mode().IsRegular() {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes, err
}

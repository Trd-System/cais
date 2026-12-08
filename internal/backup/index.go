package backup

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trdSystemDev/cais/internal/fsx"
)

// Pack e um pacote que esta na nuvem.
type Pack struct {
	// Recipient e a chave publica com que foi criptografado: trocada a
	// chave, o que esta em pacotes antigos sobe de novo.
	Recipient string           `json:"recipient"`
	Created   time.Time        `json:"created"`
	Size      int64            `json:"size"`
	Blobs     map[string]int64 `json:"blobs"` // SHA-256 -> tamanho

	retired bool // Retire: nao serve mais pro backup novo
}

// Index e o que a VPS sabe dos pacotes na nuvem: ela nao tem a chave
// privada, entao nao da pra perguntar a eles. Perdido (VPS nova), os
// arquivos sobem de novo e nada e apagado sem certeza (Garbage).
type Index struct {
	// Folder e a pasta na nuvem; outra pasta, outro indice.
	Folder string           `json:"folder"`
	Packs  map[string]*Pack `json:"packs"`
	// Backups sao os pacotes que cada backup do dia usa.
	Backups map[string][]string `json:"backups"`

	path string
}

// LoadIndex le o indice de path; de outra pasta, ilegivel ou ausente,
// comeca vazio.
func LoadIndex(path, folder string) (*Index, error) {
	ix := &Index{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err != nil || json.Unmarshal(data, ix) != nil || ix.Folder != folder {
		ix = &Index{Folder: folder}
	}
	if ix.Packs == nil {
		ix.Packs = map[string]*Pack{}
	}
	if ix.Backups == nil {
		ix.Backups = map[string][]string{}
	}
	ix.path = path
	return ix, nil
}

// Save grava o indice.
func (ix *Index) Save() error {
	data, err := json.Marshal(ix)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(ix.path), 0o700); err != nil {
		return err
	}
	return fsx.WriteAtomic(ix.path, data, 0o600)
}

// Sync acerta o indice com a nuvem: sai o pacote que sumiu (apagado na mao;
// o que estava nele sobe de novo) e o backup que nao esta la (o envio falhou
// ou a retencao passou).
func (ix *Index) Sync(files []File) {
	there := names(files)
	for name := range ix.Packs {
		if !there[name] {
			delete(ix.Packs, name)
		}
	}
	for name := range ix.Backups {
		if !there[name] {
			delete(ix.Backups, name)
		}
	}
}

// Has diz se a nuvem ainda tem tudo o que o manifesto usa, na chave atual.
func (ix *Index) Has(m *Manifest, recipient string) bool {
	for _, p := range m.Packs {
		if pack := ix.Packs[p]; pack == nil || pack.Recipient != recipient {
			return false
		}
	}
	return true
}

func names(files []File) map[string]bool {
	out := make(map[string]bool, len(files))
	for _, f := range files {
		out[f.Name] = true
	}
	return out
}

// lookup e em que pacote esta cada conteudo, so dos que a chave atual abre.
func (ix *Index) lookup(recipient string) map[string]string {
	out := map[string]string{}
	// o mesmo conteudo em dois pacotes: vale o mais novo, e o velho esvazia
	order := slices.SortedFunc(maps.Keys(ix.Packs), func(a, b string) int {
		return cmp.Or(ix.Packs[a].Created.Compare(ix.Packs[b].Created), strings.Compare(a, b))
	})
	for _, name := range order {
		p := ix.Packs[name]
		if p.Recipient != recipient || p.retired {
			continue
		}
		for h := range p.Blobs {
			out[h] = name
		}
	}
	return out
}

// Quando um pacote deixa de servir: menos de minLive% dele ainda esta em
// uso, ou ha mais de maxSmall pacotes pequenos (um por dia, cada um com meia
// duzia de arquivos, deixaria o restore com centenas de downloads).
const (
	minLive   = 40
	smallPack = 32 << 20
	maxSmall  = 40
)

// Retire aposenta os pacotes que nao compensam mais: o que ainda vale neles
// sobe num pacote novo (lido dos volumes), e eles saem da nuvem com os
// backups antigos que os usam. last sao os manifestos do ultimo backup.
func (ix *Index) Retire(last []*Manifest) {
	live := map[string]int64{}
	seen := map[string]bool{}
	for _, m := range last {
		for _, v := range m.Volumes {
			for _, e := range v.Entries {
				if e.Hash != "" && !seen[e.Hash] && e.Pack < len(m.Packs) {
					seen[e.Hash] = true
					live[m.Packs[e.Pack]] += e.Size
				}
			}
		}
	}
	// pacote que nenhum backup usa ainda e o de um backup que parou no meio:
	// e o que ele ja adiantou
	used := map[string]bool{}
	for _, packs := range ix.Backups {
		for _, p := range packs {
			used[p] = true
		}
	}
	var small []*Pack
	for name, p := range ix.Packs {
		if !used[name] {
			continue
		}
		var total int64
		for _, n := range p.Blobs {
			total += n
		}
		if live[name]*100 < total*minLive {
			p.retired = true
		} else if p.Size < smallPack {
			small = append(small, p)
		}
	}
	if len(small) > maxSmall {
		for _, p := range small {
			p.retired = true
		}
	}
}

// orphanAge e a idade minima de um pacote sem dono pra sair: um mais novo
// pode ser de um backup que ainda nao terminou.
const orphanAge = 48 * time.Hour

// Garbage sao os pacotes que nenhum backup da nuvem usa mais. files e a
// pasta como esta agora. Se ha backup que o indice nao conhece (feito por
// outra VPS, ou antes de o indice se perder), nada sai: ele pode usar
// qualquer um. Passada a retencao dele, a limpeza volta.
func (ix *Index) Garbage(files []File, now time.Time) []File {
	used := map[string]bool{}
	for _, f := range files {
		if !IsBackup(f.Name) {
			continue
		}
		packs, ok := ix.Backups[f.Name]
		if !ok {
			return nil
		}
		for _, p := range packs {
			used[p] = true
		}
	}
	var out []File
	for _, f := range files {
		if IsPack(f.Name) && !used[f.Name] && f.Created.Before(now.Add(-orphanAge)) {
			out = append(out, f)
		}
	}
	return out
}

// PacksOf sao os pacotes que os manifestos usam, sem repetir.
func PacksOf(ms []*Manifest) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.Packs...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

package fsx

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Exchange troca a e b de lugar numa operacao so (mesmo disco): uma queda
// no meio nunca deixa nenhum dos dois faltando.
func Exchange(a, b string) error {
	if err := unix.Renameat2(unix.AT_FDCWD, a, unix.AT_FDCWD, b, unix.RENAME_EXCHANGE); err != nil {
		return &os.LinkError{Op: "exchange", Old: a, New: b, Err: err}
	}
	if err := SyncDir(filepath.Dir(a)); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(b))
}

package backup

import (
	"io/fs"
	"syscall"
)

// statEntry completa a entrada com o que so o stat do Linux diz.
func statEntry(e *Entry, info fs.FileInfo) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		e.UID, e.GID, e.Ino = int(st.Uid), int(st.Gid), st.Ino
		e.CTime = st.Ctim.Nano()
	}
}

// openFlags: um fifo no lugar do arquivo nao prende a leitura.
const openFlags = syscall.O_NONBLOCK | syscall.O_NOFOLLOW

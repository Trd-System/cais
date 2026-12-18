//go:build unix

package rpc

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// writeWithFile manda b com o descritor de f junto (SCM_RIGHTS).
func writeWithFile(uc *net.UnixConn, b []byte, f *os.File) error {
	_, _, err := uc.WriteMsgUnix(b, syscall.UnixRights(int(f.Fd())), nil)
	return err
}

// readWithFile le uma mensagem em buf. file abre o descritor que veio junto;
// so faz sentido chamar se a mensagem nao for um erro.
func readWithFile(uc *net.UnixConn, buf []byte) (n int, file func() (*os.File, error), err error) {
	oob := make([]byte, syscall.CmsgSpace(4))
	n, oobn, _, _, err := uc.ReadMsgUnix(buf, oob)
	if err != nil {
		return 0, nil, err
	}
	return n, func() (*os.File, error) {
		scms, err := syscall.ParseSocketControlMessage(oob[:oobn])
		if err != nil || len(scms) == 0 {
			return nil, errors.New("o daemon nao mandou o terminal")
		}
		fds, err := syscall.ParseUnixRights(&scms[0])
		if err != nil || len(fds) == 0 {
			return nil, errors.New("o daemon nao mandou o terminal")
		}
		for _, fd := range fds[1:] {
			syscall.Close(fd)
		}
		return os.NewFile(uintptr(fds[0]), "pty"), nil
	}, nil
}

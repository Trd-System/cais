//go:build !unix

package rpc

import (
	"errors"
	"net"
	"os"
)

// O Windows nao passa descritor pelo socket. O daemon e a VPS sao Linux: la,
// o shell de um container abre pelo cais -r NOME app shell.
var errNoFilePassing = errors.New("o shell de um container so abre na VPS: cais -r NOME app shell APP")

func writeWithFile(*net.UnixConn, []byte, *os.File) error { return errNoFilePassing }

func readWithFile(*net.UnixConn, []byte) (int, func() (*os.File, error), error) {
	return 0, nil, errNoFilePassing
}

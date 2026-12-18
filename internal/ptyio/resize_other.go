//go:build !unix

package ptyio

import (
	"io"
	"os"
)

// followSize nao faz nada: no Windows nao ha pty do daemon (o cais de la so
// fala com as VPS pelo ssh, que cuida do tamanho da janela).
func followSize(*os.File, io.Writer) (stop func()) { return func() {} }

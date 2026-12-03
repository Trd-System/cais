package ui

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// os testes nao mexem na area de transferencia de quem roda
	nativeCopy = func(string) {}
	os.Exit(m.Run())
}

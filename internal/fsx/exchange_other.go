//go:build !linux

package fsx

import "errors"

// Exchange so existe no Linux (a VPS).
func Exchange(a, b string) error { return errors.New("troca de pastas so no Linux") }

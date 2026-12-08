//go:build !linux

package backup

import "io/fs"

// Fora do Linux o cais e so cliente: nunca le volumes.
func statEntry(*Entry, fs.FileInfo) {}

const openFlags = 0

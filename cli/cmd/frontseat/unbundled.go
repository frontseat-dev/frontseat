//go:build !bundledbridge && (!linux || cgo)

package main

import "errors"

func bridgeBinary() ([]byte, error) {
	return nil, errors.New("container services need a bundled Linux bridge: build frontseat with mise run build")
}

//go:build !bundledbridge && linux && !cgo

package main

import "os"

// A static Linux self-build can run as its own bridge inside the container.
func bridgeBinary() ([]byte, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

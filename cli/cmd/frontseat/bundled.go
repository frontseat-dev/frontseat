//go:build bundledbridge

package main

import _ "embed"

//go:embed bridge-linux
var linuxBridge []byte

func bridgeBinary() ([]byte, error) { return linuxBridge, nil }

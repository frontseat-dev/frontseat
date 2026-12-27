// Package testgrid selects an explicitly configured REAPI integration endpoint.
package testgrid

import (
	"os"
	"runtime"
	"testing"
)

const Variable = "FRONTSEAT_TEST_GRID"
const GoProxy = "https://proxy.golang.org"

func Address(t testing.TB) string {
	t.Helper()
	address := os.Getenv(Variable)
	if address == "" {
		t.Skip("set FRONTSEAT_TEST_GRID to run REAPI integration tests")
	}
	return address
}

func Assets(t testing.TB) string {
	t.Helper()
	if address := os.Getenv("FRONTSEAT_TEST_ASSETS"); address != "" {
		return address
	}
	return Address(t)
}

// Architecture is the Linux worker CPU for the test grid.
func Architecture() string {
	if os.Getenv("FRONTSEAT_TEST_COMPOSE") == "1" {
		return "arm64"
	}
	return runtime.GOARCH
}

func Platform() map[string]string {
	return map[string]string{"OSFamily": "linux", "ISA": map[string]string{"arm64": "aarch64", "amd64": "x86-64"}[Architecture()]}
}

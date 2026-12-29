//go:build !darwin

package embedded

import "github.com/buildbarn/bb-remote-execution/pkg/builder"

type runnerMounts struct {
	shared builder.LocalBuildExecutorOption
}

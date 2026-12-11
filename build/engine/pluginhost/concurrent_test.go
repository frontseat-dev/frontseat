package pluginhost_test

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// A fresh process is essential: another test may already have initialized
// Wazero's package-global version cache before these calls overlap. It is
// started with a role, so that TestMain sets nothing up in it either:
// keeping compiled plugins on disk (pluginhosttest.KeepCompiled) makes a
// compilation cache, which initializes that version cache too.
func TestPluginHostsCanBeCreatedConcurrentlyFromCold(t *testing.T) {
	t.Parallel()
	if os.Getenv(compiledRole) != cold {
		inAProcessOfItsOwn(t, "", cold)
		return
	}
	start := make(chan struct{})
	errors := make(chan error, 32)
	var running sync.WaitGroup
	for range 32 {
		running.Go(func() {
			<-start
			host, err := pluginhost.New(context.Background())
			if err == nil {
				err = host.Close(context.Background())
			}
			errors <- err
		})
	}
	close(start)
	running.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Error(err)
		}
	}
}

// cold is the role of a process in which nothing of wazero has been made
// before the test does.
const cold = "cold"

package telemetry

import (
	"context"
	"testing"
	"time"
)

// Providers are shut down at once, so that one whose collector does not
// answer leaves the others the time given: each is handed a context that
// has not ended, though the one before it spends all of it.
func TestEachProviderIsGivenTheWholeTimeToShutDown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	ended := make(chan error, 1)
	err := together(ctx, []func(context.Context) error{
		func(ctx context.Context) error {
			<-ctx.Done()
			return nil
		},
		func(ctx context.Context) error {
			ended <- ctx.Err()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-ended; err != nil {
		t.Errorf("a provider was given a context that had ended: %v", err)
	}
}

package telemetry_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/core/telemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// held is an exporter whose every export waits until it is let go or
// given up, and then keeps what it was given where it was let go.
type held struct {
	let chan struct{}
	// gaveUp is told of each export given up.
	gaveUp chan struct{}
	mu     sync.Mutex
	// asked is how many exports were asked for; sent, the names of the
	// spans it kept.
	asked int
	sent  []string
	// shut is whether it was shut down.
	shut bool
}

func holding() *held { return &held{let: make(chan struct{}), gaveUp: make(chan struct{}, 8)} }

func (h *held) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	h.mu.Lock()
	h.asked++
	h.mu.Unlock()
	select {
	case <-h.let:
	case <-ctx.Done():
		h.gaveUp <- struct{}{}
		return ctx.Err()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, span := range spans {
		h.sent = append(h.sent, span.Name())
	}
	return nil
}

func (h *held) Shutdown(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.shut = true
	return nil
}

func (h *held) said() (asked int, sent []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asked, append([]string(nil), h.sent...)
}

// batched is signals whose spans are exported in batches, as Setup's are,
// every five seconds, through exporter.
func batched(t *testing.T, exporter sdktrace.SpanExporter) *telemetry.Signals {
	t.Helper()
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter))
	signals, err := telemetry.New(provider, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		given, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		signals.Flushed(given)
		_ = provider.Shutdown(given)
	})
	return signals
}

// A flush sends what has ended at once, long before its batch would be.
func TestAFlushSendsWhatHasEndedAtOnce(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	signals := batched(t, exporter)
	_, span := telemetry.Root(context.Background(), signals.Traces, "ended")
	span.End()

	signals.Flush(time.Minute)

	if got := exporter.GetSpans(); len(got) != 1 || got[0].Name != "ended" {
		t.Fatalf("a flush sent %v, want the span that had ended", got)
	}
}

// A flush that is not answered returns at its ceiling, and what it was
// sending is not given up: it is sent once it is answered. Its control,
// one answered at once, returns at once.
func TestAFlushNotAnsweredReturnsAtItsCeilingAndStillSends(t *testing.T) {
	exporter := holding()
	signals := batched(t, exporter)
	_, span := telemetry.Root(context.Background(), signals.Traces, "ended")
	span.End()
	const ceiling = 100 * time.Millisecond

	began := time.Now()
	signals.Flush(ceiling)
	took := time.Since(began)

	if took < ceiling || took > ceiling+time.Second {
		t.Errorf("a flush that was not answered returned after %v, want %v", took, ceiling)
	}
	close(exporter.let)
	signals.Flushed(context.Background())
	if _, sent := exporter.said(); len(sent) != 1 || len(exporter.gaveUp) != 0 {
		t.Errorf("once answered, the flush sent %v and gave up %d, want the span that had ended", sent, len(exporter.gaveUp))
	}

	// The control: answered at once, it returns at once.
	answered := batched(t, tracetest.NewInMemoryExporter())
	began = time.Now()
	answered.Flush(time.Minute)
	if took := time.Since(began); took > time.Second {
		t.Errorf("a flush answered at once returned after %v", took)
	}
}

// What a flush is still sending when the signals are let go of is given
// up once half the time given has passed, nothing is sent afterwards,
// and the providers are left the rest to shut down in.
func TestWhatAFlushStillSendsIsGivenUpWhenTheSignalsAreLetGo(t *testing.T) {
	exporter := holding()
	signals := batched(t, exporter)
	_, span := telemetry.Root(context.Background(), signals.Traces, "ended")
	span.End()
	signals.Flush(time.Millisecond)

	given, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	signals.Flushed(given)

	select {
	case <-exporter.gaveUp:
	case <-time.After(10 * time.Second):
		t.Fatal("what the flush was sending was not given up")
	}
	_, after := telemetry.Root(context.Background(), signals.Traces, "after")
	after.End()
	began := time.Now()
	signals.Flush(time.Minute)
	if took := time.Since(began); took > time.Second {
		t.Errorf("a flush after the signals were let go of took %v", took)
	}
	if asked, sent := exporter.said(); asked != 1 || len(sent) != 0 {
		t.Errorf("let go of, the exporter was asked %d times and sent %v, want the one export given up", asked, sent)
	}
	close(exporter.let)
	if err := signals.Traces.(*sdktrace.TracerProvider).Shutdown(given); err != nil {
		t.Fatalf("the provider could not be shut down in what was left of the time given: %v", err)
	}
	exporter.mu.Lock()
	defer exporter.mu.Unlock()
	if !exporter.shut {
		t.Error("the exporter was not shut down")
	}
}

// With no signals, a flush does nothing.
func TestAFlushOfNoSignalsDoesNothing(t *testing.T) {
	var none *telemetry.Signals
	none.Flush(time.Minute)
	none.Flushed(context.Background())
}

// Two runs that end at once each flush, and letting go of the signals
// waits for both, sends what each held, and admits no flush after.
func TestLettingGoWaitsForEveryFlushUnderWay(t *testing.T) {
	exporter := holding()
	signals := batched(t, exporter)
	for _, name := range []string{"first", "second"} {
		_, span := telemetry.Root(context.Background(), signals.Traces, name)
		span.End()
		signals.Flush(time.Millisecond)
	}

	letGo := make(chan struct{})
	go func() {
		signals.Flushed(context.Background())
		close(letGo)
	}()
	select {
	case <-letGo:
		t.Fatal("the signals were let go of while their flushes were not answered")
	case <-time.After(100 * time.Millisecond):
	}
	close(exporter.let)
	<-letGo

	asked, sent := exporter.said()
	if !slices.Contains(sent, "first") || !slices.Contains(sent, "second") {
		t.Errorf("the flushes sent %v, want both runs' spans", sent)
	}
	_, after := telemetry.Root(context.Background(), signals.Traces, "after")
	after.End()
	signals.Flush(time.Minute)
	if again, _ := exporter.said(); again != asked {
		t.Errorf("a flush after the signals were let go of asked the exporter again: %d, then %d", asked, again)
	}
}

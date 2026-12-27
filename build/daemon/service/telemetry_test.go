package service

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/core/telemetry"
	"github.com/frontseat-dev/frontseat/internal/testing/testtelemetry"
)

// exporting serves the build API over a workspace, its runs exported as
// a daemon's are (telemetry.Setup), over OTLP/gRPC to endpoint and as
// often as the SDK does: spans every five seconds, measurements every
// minute. What is still being sent when the test ends is given up.
func exporting(t *testing.T, workspace, endpoint string) clients {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	signals, stop, err := telemetry.Setup(context.Background(), "frontseat")
	t.Cleanup(func() {
		given, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_ = stop(given)
	})
	if err != nil {
		t.Fatal(err)
	}
	return serveAs(t, configuration{Workspace: workspace, Mounted: true, Executor: scripted{}, Telemetry: signals})
}

// A run's spans, its measurements and what it said have been sent by the
// time it is said to have ended, so whoever saw it end finds them where
// they were sent, without waiting: read once, long before the SDK would
// have sent them of itself.
func TestWhatARunExportedHasBeenSentWhenItEnds(t *testing.T) {
	collector := testtelemetry.Start(t)
	c := exporting(t, oneModule(t), collector.Endpoint)

	run := succeeded(t, c, create(t, c.builds))

	names := map[string]bool{}
	for _, span := range collector.TraceSpansFor("cicd.pipeline.run.id", run.GetId()) {
		names[span.GetName()] = true
	}
	for _, name := range []string{"BUILD build", "evaluate", "execute", "action"} {
		if !names[name] {
			t.Errorf("no %q span of the run had been sent when it ended; sent: %v", name, names)
		}
	}
	sent := collector.Snapshot()
	measured := false
	for _, resource := range sent.Metrics {
		for _, scope := range resource.GetScopeMetrics() {
			for _, metric := range scope.GetMetrics() {
				measured = measured || metric.GetName() == "cicd.pipeline.run.duration"
			}
		}
	}
	if !measured {
		t.Error("the run's duration had not been sent when it ended")
	}
	said := false
	for _, resource := range sent.Logs {
		for _, scope := range resource.GetScopeLogs() {
			for _, record := range scope.GetLogRecords() {
				said = said || record.GetBody().GetStringValue() == "build finished"
			}
		}
	}
	if !said {
		t.Error("that the run finished had not been sent when it ended")
	}
}

// A collector that does not answer holds a run's end for sentWithin and
// no longer, and the run ends as it would have: its last action
// finished, then its end, with no more than sentWithin and a little
// between them.
func TestACollectorThatDoesNotAnswerHoldsARunsEndNoLongerThanTheCeiling(t *testing.T) {
	silent := silentCollector(t)
	c := exporting(t, oneModule(t), silent)

	run := succeeded(t, c, create(t, c.builds))

	told := events(t, c.builds, run.GetId(), 1)
	if len(told) < 2 || told[len(told)-1].GetFinished() == nil {
		t.Fatalf("the run's events do not end with its end: %v", told)
	}
	held := told[len(told)-1].GetTime().AsTime().Sub(told[len(told)-2].GetTime().AsTime())
	// The collector was asked and did not answer: the run waited for it.
	if held < sentWithin {
		t.Errorf("the run ended %v after its last action, before the collector was given %v", held, sentWithin)
	}
	if held > sentWithin+500*time.Millisecond {
		t.Errorf("the run ended %v after its last action: a collector that does not answer held it past %v", held, sentWithin)
	}
}

// silentCollector is the address of a collector that takes connections
// and never answers on them, until the test ends.
func silentCollector(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var taken []net.Conn
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				for _, conn := range taken {
					_ = conn.Close()
				}
				return
			}
			taken = append(taken, conn)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return "http://" + listener.Addr().String()
}

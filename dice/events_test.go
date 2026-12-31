package dice

import (
	"strings"
	"testing"
)

func TestBuck2DetectCycles(t *testing.T) {
	for text, want := range map[string]DetectCycles{"enabled": CyclesEnabled, "ENABLED": CyclesEnabled, "disabled": CyclesDisabled, "DISABLED": CyclesDisabled} {
		var mode DetectCycles
		if err := mode.UnmarshalText([]byte(text)); err != nil || mode != want {
			t.Fatal(text, mode, err)
		}
		log := &cycleLog{t: t, guards: make(map[epochFib]*fibGuard)}
		tx := inject(t, NewEngineWithOptions[*inputs](Options{CycleDetector: log, DetectCycles: mode}))
		_, err := Compute(tx, epochFib(1))
		if want == CyclesDisabled && (err == nil || err.Error() != "missing cycle guard for active key") {
			t.Fatal(text, err)
		}
		if (err == nil) != (want == CyclesEnabled) || (len(log.guards) > 0) != (want == CyclesEnabled) {
			t.Fatal(text, err)
		}
	}
	mode := CyclesDisabled
	if err := mode.UnmarshalText([]byte("DİSABLED")); err == nil {
		t.Fatal("accepted non-ASCII mode")
	}
	if err := mode.UnmarshalText([]byte("foo")); err == nil || !strings.Contains(err.Error(), "foo") || mode != CyclesDisabled {
		t.Fatal(mode, err)
	}
}

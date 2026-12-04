package evaluate

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// What is planned counts each Plan it asks, as a project found is
// counted, so that a run of a program and a release say the plugins they
// asked to plan as a build does. The control is the count before
// planning, of Analyze's answers alone.
func TestWhatIsPlannedForARunCountsThePlansItAsked(t *testing.T) {
	out, fake, asked := evaluated(t, compiles, dotnet("app", "App", true), dotnet("lib", "Lib", true))
	found := out.Asked + out.Again
	if found == 0 {
		t.Fatal("the control: finding the projects asked nothing")
	}
	left := map[model.Label]Evaluated{label("app", "evaluate"): evaluatedOf("{}"), label("lib", "evaluate"): evaluatedOf("{}")}
	if _, err := plansBuild(t, fake, &out, left); err != nil {
		t.Fatal(err)
	}
	if planned := out.Asked + out.Again - found; planned != len(*asked) || planned != 2 {
		t.Errorf("planning counted %d answers, and asked %d Plans; want the two Plans counted", planned, len(*asked))
	}
}

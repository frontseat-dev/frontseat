package cmd

import (
	"context"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1/buildv1alpha1connect"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// generate asks for a build that keeps what generates source of what it
// is pointed at, with the profile given and --fix as it is given, and
// exits as the build did. The control is build, which keeps every
// action and asks for none of it.
func TestGenerateKeepsWhatGeneratesSourceOfWhatItIsPointedAt(t *testing.T) {
	g := &graphed{}
	printed, code, err := asking(t, g, "generate", "gateway", "platform/", "--profile", "production", "--fix")
	if err != nil || code != 3 || !strings.Contains(printed, "TESTS_FAILED") {
		t.Fatalf("generate ended %d, %v, printing\n%s", code, err, printed)
	}
	if len(g.built) != 1 || !g.built[0].GetGenerates() || g.built[0].GetTests() || len(g.built[0].GetOnly()) != 0 || strings.Join(g.built[0].GetTargets(), ",") != "gateway,platform/" || g.built[0].GetProfile() != typev1.Profile_PROFILE_PRODUCTION || !g.built[0].GetFix() {
		t.Errorf("generate asked for %v", g.built)
	}
	if _, _, err := asking(t, g, "build", "gateway"); err != nil || len(g.built) != 2 || g.built[1].GetGenerates() {
		t.Errorf("build asked for %v (%v)", g.built, err)
	}
}

// noGenerators is a daemon whose build of what generates source of what
// it was pointed at found nothing that does, and a Buf template there
// that takes no part.
type noGenerators struct{ graphed }

func (n *noGenerators) StreamBuildEvents(_ context.Context, _ *buildv1.StreamBuildEventsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildEventsServerStream) error {
	return stream.Send(&buildv1.StreamBuildEventsResponse{Events: []*buildv1.BuildEvent{{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		Id: "build_1", Failure: "nothing examples/ points at generates source", ExitCode: buildv1.ExitCode_EXIT_CODE_NO_GENERATORS_FOUND,
		Ungenerated: []*buildv1.GeneratorConfiguration{{Repository: "lab", Path: "examples/buf.gen.yaml", Plugin: "buf", Enable: "spec.frontseat.generators: [buf.gen.yaml] in lab/examples/catalog-info.yaml"}},
	}}}}}})
}

// generate of what holds nothing that generates source exits 4, as test
// of what holds no test does, and says each configuration found there
// that takes no part with the line that would enable it.
func TestGenerateOfWhatHoldsNoGeneratorExitsFourAndSaysWhatWouldEnableOne(t *testing.T) {
	n := &noGenerators{}
	printed, code, err := runAt(t, context.Background(), serving(t, func(api *connect.Server) {
		buildv1alpha1connect.RegisterBuildServiceHandler(api, n)
	}), "generate", "lab/examples/")
	if err != nil || code != 4 || !strings.Contains(printed, "NO_GENERATORS_FOUND") || len(n.built) != 1 || !n.built[0].GetGenerates() {
		t.Errorf("generate of what holds nothing that generates ended %d, %v, printing\n%s", code, err, printed)
	}
	if !strings.Contains(printed, "found, not generated  lab/examples/buf.gen.yaml  (buf)\n        to generate it: spec.frontseat.generators: [buf.gen.yaml] in lab/examples/catalog-info.yaml\n") {
		t.Errorf("generate did not say what would enable the template it found, printing\n%s", printed)
	}
}

// query of the workspace, and of a path, says each generator
// configuration found there that takes no part; one that something
// generates from is not said.
func TestQuerySaysWhatIsFoundAndNotGenerated(t *testing.T) {
	g := &graphed{generators: []*buildv1.GeneratorConfiguration{
		{Repository: "libs", Path: "money/buf.gen.yaml", Plugin: "buf", Producers: []string{"//libs/money:buf.generate"}},
		{Repository: "libs", Path: "money/examples/buf.gen.yaml", Plugin: "buf", Enable: "spec.frontseat.generators: [examples/buf.gen.yaml] in libs/money/catalog-info.yaml"},
	}}
	const said = "found, not generated  libs/money/examples/buf.gen.yaml  (buf)\n  to generate it: spec.frontseat.generators: [examples/buf.gen.yaml] in libs/money/catalog-info.yaml\n"
	for _, args := range [][]string{{"query"}, {"query", "libs/"}} {
		printed, code, err := asking(t, g, args...)
		if err != nil || code != 0 || !strings.HasSuffix(printed, said) || strings.Contains(printed, "libs/money/buf.gen.yaml") {
			t.Errorf("%v ended %d, %v, printing\n%s", args, code, err, printed)
		}
	}
	if printed, _, err := asking(t, g, "query", "platform/"); err != nil || strings.Contains(printed, "found, not generated") {
		t.Errorf("query of another path said what is found beneath none of it: %v\n%s", err, printed)
	}
}

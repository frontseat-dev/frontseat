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
	printed, code, err := asking(t, g, "generate", "gateway", "platform/", "--config", "production", "--fix")
	if err != nil || code != 3 || !strings.Contains(printed, "TESTS_FAILED") {
		t.Fatalf("generate ended %d, %v, printing\n%s", code, err, printed)
	}
	if len(g.built) != 1 || (g.built[0].GetOperation() != buildv1.BuildOperation_BUILD_OPERATION_GENERATE) || (g.built[0].GetOperation() == buildv1.BuildOperation_BUILD_OPERATION_TEST) || len(g.built[0].GetOnly()) != 0 || strings.Join(g.built[0].GetTargets(), ",") != "gateway,platform/" || g.built[0].GetConfig() != typev1.Profile_PROFILE_PRODUCTION || !g.built[0].GetFix() {
		t.Errorf("generate asked for %v", g.built)
	}
	if _, _, err := asking(t, g, "build", "gateway"); err != nil || len(g.built) != 2 || (g.built[1].GetOperation() == buildv1.BuildOperation_BUILD_OPERATION_GENERATE) {
		t.Errorf("build asked for %v (%v)", g.built, err)
	}
}

// noGenerators is a daemon whose build of what generates source of what
// it was pointed at found nothing that does.
type noGenerators struct{ graphed }

func (n *noGenerators) StreamBuildEvents(_ context.Context, _ *buildv1.StreamBuildEventsRequest, stream buildv1alpha1connect.BuildServiceStreamBuildEventsServerStream) error {
	return stream.Send(&buildv1.StreamBuildEventsResponse{Events: []*buildv1.BuildEvent{{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{
		Id: "build_1", Failure: "nothing examples/ points at generates source", ExitCode: buildv1.ExitCode_EXIT_CODE_NO_GENERATORS_FOUND,
	}}}}}})
}

// generate of what holds nothing that generates source exits 4, as test
// of what holds no test does, and says so.
func TestGenerateOfWhatHoldsNoGeneratorExitsFour(t *testing.T) {
	n := &noGenerators{}
	printed, code, err := runAt(t, context.Background(), serving(t, func(api *connect.Server) {
		buildv1alpha1connect.RegisterBuildServiceHandler(api, n)
	}), "generate", "lab/examples/")
	if err != nil || code != 4 || !strings.Contains(printed, "NO_GENERATORS_FOUND") || !strings.Contains(printed, "nothing examples/ points at generates source") || len(n.built) != 1 || (n.built[0].GetOperation() != buildv1.BuildOperation_BUILD_OPERATION_GENERATE) {
		t.Errorf("generate of what holds nothing that generates ended %d, %v, printing\n%s", code, err, printed)
	}
}

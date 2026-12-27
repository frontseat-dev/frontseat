package checkout_test

import (
	"strings"
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	. "github.com/onsi/gomega"
)

// Generated source dependencies / Buf generates this repository's protobuf and Connect API for the real client build.
func TestBufGeneratesThisRepositorySProtobufAndConnectAPIForTheRealClientBuild(t *testing.T) {
	t.Parallel()
	spec := ownCheckout(t)

	// The contracts' Buf workspace generates the Go SDK's API into
	// sdk/go/api, which the Go SDK's catalog file says it does, and the
	// client is built from what the worker generated.
	built := spec.compile("./cli")
	spec.successful(built)
	spec.Expect(built.actions).To(HaveKey("//api:buf.generate/sdk"))

	// The control: where the Go SDK does not say so, the generator is
	// refused its directory, by name, and nothing runs.
	spec.edit("sdk/go/catalog-info.yaml", func(consenting string) string {
		silent, _, said := strings.Cut(consenting, "  frontseat:\n")
		spec.Expect(said).To(BeTrue(), "the Go SDK's catalog file says nothing of what generates it")
		return silent
	})
	refused := spec.compile("./cli")
	spec.Expect(refused.GetExitCode()).NotTo(Equal(buildv1.ExitCode_EXIT_CODE_SUCCESS))
	spec.Expect(refused.GetFailure()).To(SatisfyAll(ContainSubstring("//api:buf.generate/sdk generates sdk/go/api"), ContainSubstring("does not say"), ContainSubstring("spec.frontseat.generated")))
	spec.Expect(refused.actions).To(BeEmpty())
}

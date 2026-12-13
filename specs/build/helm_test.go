package build_test

import (
	"fmt"
	"strings"
	"testing"

	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"

	. "github.com/onsi/gomega"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
)

// A directory that holds a Chart.yaml is a Helm chart: Helm lints it and
// renders it, on the grid, as checks. A chart that depends on another of
// the repository is handed it; Helm fetches remote dependencies from a lock or from exact versions.

// Helm charts / What helm lint finds is reported at the template's file and line, and a clean chart finds nothing.
func TestWhatHelmLintFindsIsReportedAtTheTemplatesFileAndLine(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const label = "//web:helm.lint"
	workspace := spec.helmWorkspace()
	clean := workspace.build(of(label))
	spec.Expect(clean.outcome()).To(Equal("SUCCESS"), clean.diagnostics())
	spec.Expect(clean.outcomeOf(label)).To(Equal("passed"))
	spec.Expect(clean.diagnosticsOf(label)).To(BeEmpty())

	// Helm names the template by the chart's name, web, and the finding
	// is at the file of the repository: here the same place.
	workspace.write("web/templates/a.yaml", "apiVersion: v1\nkind: {{ nofunc }}\n")
	found := workspace.build(of(label))
	spec.Expect(found.outcomeOf(label)).To(Equal("failed"), found.diagnostics())
	diagnostics := found.diagnosticsOf(label)
	spec.Expect(diagnostics).To(HaveLen(1), found.printed(label))
	spec.Expect(diagnostics[0].GetRuleId()).To(Equal("helm/lint"))
	spec.Expect(diagnostics[0].GetSourceLocation().GetPath()).To(Equal("web/templates/a.yaml"))
	spec.Expect(diagnostics[0].GetSourceLocation().GetLine()).To(BeEquivalentTo(2))
	spec.Expect(diagnostics[0].GetMessage()).To(ContainSubstring(`function "nofunc" not defined`))
}

// Helm charts / A chart Helm cannot render fails its template, and one it can passes.
func TestAChartHelmCannotRenderFailsItsTemplate(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const label = "//web:helm.template"
	workspace := spec.helmWorkspace()
	rendered := workspace.build(of(label))
	spec.Expect(rendered.outcomeOf(label)).To(Equal("passed"), rendered.diagnostics())
	workspace.write("web/templates/a.yaml", "apiVersion: v1\nkind: {{ .Values.greeting.missing.deeper }}\n")
	failed := workspace.build(of(label))
	spec.Expect(failed.outcomeOf(label)).To(Equal("failed"), failed.diagnostics())
	diagnostics := failed.diagnosticsOf(label)
	spec.Expect(diagnostics).NotTo(BeEmpty(), failed.printed(label))
	spec.Expect(diagnostics[0].GetRuleId()).To(Equal("helm/template"))
	spec.Expect(diagnostics[0].GetSourceLocation().GetPath()).To(Equal("web/templates/a.yaml"))
}

// Helm charts / A remote chart version range without a lock is refused by name, and one that depends on a chart of the repository is handed it.
func TestARemoteChartVersionRangeWithoutALockIsRefusedByName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const label = "//web:helm.template"
	workspace := spec.helmWorkspace()
	workspace.write("common/Chart.yaml", "apiVersion: v2\nname: common\nversion: 0.2.0\ntype: library\n")
	workspace.write("common/templates/_greeting.tpl", "{{- define \"common.greeting\" -}}from-common{{- end -}}\n")
	depending := func(repository string) string {
		return "apiVersion: v2\nname: web\nversion: 0.1.0\nicon: https://example.com/web.png\ndependencies:\n  - name: common\n    version: 0.2.0\n    repository: " + repository + "\n"
	}
	workspace.write("web/templates/a.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\ndata:\n  greeting: {{ include \"common.greeting\" . | quote }}\n")

	// The control: common, of this repository, is handed into web's
	// charts/, where Helm finds it, and its template is rendered in web's.
	// A stale copy the checkout holds there is not read beside it.
	workspace.write("web/charts/common/Chart.yaml", "apiVersion: v2\nname: common\nversion: 0.1.0\ntype: library\n")
	workspace.write("web/charts/common/templates/_greeting.tpl", "{{- define \"common.greeting\" -}}stale{{- end -}}\n")
	workspace.write("web/Chart.yaml", depending("file://../common"))
	served := workspace.build(of(label, "//web:helm.lint"))
	spec.Expect(served.outcome()).To(Equal("SUCCESS"), served.diagnostics())
	spec.Expect(served.printed(label)).To(ContainSubstring("from-common"))
	spec.Expect(served.printed(label)).NotTo(ContainSubstring("stale"))

	// The stale copy goes, or the chart fetched from outside would be one
	// the checkout holds in charts/ already, and served.
	workspace.remove("web/charts/common/Chart.yaml").remove("web/charts/common/templates/_greeting.tpl")
	workspace.write("web/Chart.yaml", strings.Replace(depending("oci://registry.example.com/charts"), "version: 0.2.0", "version: ^0.2.0", 1))
	failure := workspace.projectFailure()
	spec.Expect(failure.GetCode()).To(Equal(int32(codes.FailedPrecondition)))
	spec.Expect(failure.GetDetails()).To(HaveLen(2))
	reason := new(errdetails.ErrorInfo)
	spec.Expect(failure.GetDetails()[0].UnmarshalTo(reason)).To(Succeed())
	spec.Expect(reason.GetReason()).To(Equal("FLOATING_VERSION"))
	finding := new(typev1.Diagnostic)
	spec.Expect(failure.GetDetails()[1].UnmarshalTo(finding)).To(Succeed())
	spec.Expect(finding.GetSourceLocation().GetPath()).To(Equal("web/Chart.yaml"))
	spec.Expect(finding.GetSourceLocation().GetLine()).To(BeEquivalentTo(6))
	refused := workspace.build(of(label))
	spec.Expect(refused.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(refused.actions()).To(BeEmpty())
}

// Helm charts / A chart held in charts/ under another name is found by Helm by the name inside it, and one that is not the dependency fails Helm's own render.
func TestAChartHeldInChartsUnderAnotherNameIsFoundByTheNameInsideIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const label = "//web:helm.template"
	workspace := spec.helmWorkspace()
	workspace.write("web/Chart.yaml", "apiVersion: v2\nname: web\nversion: 0.1.0\nicon: https://example.com/web.png\ndependencies:\n  - name: common\n    version: 0.2.0\n    repository: oci://registry.example.com/charts\n")
	workspace.write("web/templates/a.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\ndata:\n  greeting: {{ include \"common.greeting\" . | quote }}\n")
	workspace.write("web/charts/by-hand/templates/_greeting.tpl", "{{- define \"common.greeting\" -}}by-hand{{- end -}}\n")

	// Helm knows the chart by the name its Chart.yaml gives it, whatever
	// the directory it is in is named.
	workspace.write("web/charts/by-hand/Chart.yaml", "apiVersion: v2\nname: common\nversion: 0.2.0\ntype: library\n")
	held := workspace.build(of(label, "//web:helm.lint"))
	spec.Expect(held.outcome()).To(Equal("SUCCESS"), held.diagnostics())
	spec.Expect(held.printed(label)).To(ContainSubstring("by-hand"))

	// The control: a chart there of another name is no dependency of
	// web's, and Helm says the dependency is missing.
	workspace.write("web/charts/by-hand/Chart.yaml", "apiVersion: v2\nname: other\nversion: 0.2.0\ntype: library\n")
	missing := workspace.build(of(label))
	spec.Expect(missing.outcomeOf(label)).To(Equal("failed"), missing.diagnostics())
	spec.Expect(missing.printed(label)).To(ContainSubstring("missing in charts/ directory"))
}

// Helm charts / A chart is linted and rendered with each values file of its ci/, as chart-testing does, and bare where it has none.
func TestAChartIsCheckedWithEachValuesFileOfItsCI(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.helmWorkspace()
	workspace.write("web/templates/a.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\ndata:\n  owner: {{ required \"owner.name is required\" .Values.owner.name | quote }}\n")

	// The control: bare, a value the chart requires is missing, and its
	// lint and template fail. (helm lint warns of a missing required
	// value and passes, even --strict; a value beneath one missing fails
	// it.)
	bare := workspace.build(of("web/"))
	spec.Expect(bare.actions()).To(ConsistOf("//web:helm.lint", "//web:helm.template"))
	spec.Expect(bare.failed()).To(ConsistOf("//web:helm.lint", "//web:helm.template"), bare.diagnostics())

	// With a values file of ci/ that gives it, each is run with that file
	// alone, and passes; a file of ci/ that chart-testing does not take is
	// none.
	workspace.write("web/ci/named-values.yaml", "owner:\n  name: frontseat\n")
	workspace.write("web/ci/values.yaml", "owner: {}\n")
	named := workspace.build(of("web/"))
	spec.Expect(named.outcome()).To(Equal("SUCCESS"), named.diagnostics())
	spec.Expect(named.actions()).To(ConsistOf("//web:helm.lint/named", "//web:helm.template/named"))
	spec.Expect(named.printed("//web:helm.template/named")).To(ContainSubstring(`owner: "frontseat"`))

	// A values file that does not give what the chart requires fails its
	// own render, its finding at the template that requires it, and
	// fails no check of another file.
	workspace.write("web/ci/broken-values.yaml", "owner:\n  team: none\n")
	broken := workspace.build(of("web/"))
	spec.Expect(broken.failed()).To(ContainElement("//web:helm.template/broken"), broken.diagnostics())
	spec.Expect(broken.failed()).NotTo(ContainElement("//web:helm.lint/named"))
	spec.Expect(broken.failed()).NotTo(ContainElement("//web:helm.template/named"))
	spec.Expect(broken.diagnostics()).To(ContainSubstring("web/templates/a.yaml"))
	workspace.remove("web/ci/broken-values.yaml")

	// Each reads the whole chart as Helm loads it, ci/ with it, which a
	// template may read: a change to another values file checks every
	// one again.
	workspace.write("web/ci/other-values.yaml", "owner:\n  name: other\n")
	both := workspace.build(of("web/"))
	spec.Expect(both.outcome()).To(Equal("SUCCESS"), both.diagnostics())
	owner := nonce(spec)
	workspace.write("web/ci/other-values.yaml", "owner:\n  name: "+owner+"\n")
	changed := workspace.build(of("web/"))
	spec.Expect(changed.outcome()).To(Equal("SUCCESS"), changed.diagnostics())
	spec.Expect(changed.ranOnAWorker()).To(Equal(4), changed.ranSince(both))
	spec.Expect(changed.printed("//web:helm.template/other")).To(ContainSubstring(owner))

	// Where the chart's .helmignore leaves ci/ out, Helm reads only the
	// file it is given of it: a change to another's checks that one
	// again alone.
	workspace.write("web/.helmignore", "ci/\n")
	ignoring := workspace.build(of("web/"))
	spec.Expect(ignoring.outcome()).To(Equal("SUCCESS"), ignoring.diagnostics())
	workspace.write("web/ci/other-values.yaml", "owner:\n  name: "+nonce(spec)+"\n")
	alone := workspace.build(of("web/"))
	spec.Expect(alone.outcome()).To(Equal("SUCCESS"), alone.diagnostics())
	spec.Expect(alone.ranOnAWorker()).To(Equal(2), alone.ranSince(ignoring))
}

// podinfo is a chart that depends on podinfo twice, from an OCI registry
// and from a chart repository over HTTPS, at two versions, and the lock
// `helm dependency update` wrote of it (helm 4.3.1).
const (
	podinfo       = "apiVersion: v2\nname: web\nversion: 0.1.0\nicon: https://example.com/web.png\ndependencies:\n  - name: podinfo\n    version: 6.7.1\n    repository: oci://ghcr.io/stefanprodan/charts\n  - name: podinfo\n    alias: legacy\n    version: %s\n    repository: https://stefanprodan.github.io/podinfo\n"
	podinfoLocked = "dependencies:\n- name: podinfo\n  repository: oci://ghcr.io/stefanprodan/charts\n  version: 6.7.1\n- name: podinfo\n  repository: https://stefanprodan.github.io/podinfo\n  version: %s\ndigest: sha256:%s\ngenerated: \"2026-12-05T07:39:24.165284+01:00\"\n"
)

// Helm charts / A chart that depends on charts fetched from outside is linted and rendered with what Helm fetched from its lock, and fetches again only when its lock changes.
func TestAChartIsLintedAndRenderedWithWhatHelmFetchedFromItsLock(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const (
		fetch    = "//web:helm.fetch"
		template = "//web:helm.template"
		lint     = "//web:helm.lint"
	)
	workspace := spec.helmWorkspace()
	workspace.write("web/Chart.yaml", fmt.Sprintf(podinfo, "6.6.3"))
	workspace.write("web/Chart.lock", fmt.Sprintf(podinfoLocked, "6.6.3", "a51d7e3c3c9e5406fbcfffd2ffef4a7a285db05d351609055c360e54f6f16856"))
	// What the checkout holds in charts/ is not read: the fetch is.
	workspace.write("web/charts/podinfo-6.0.0.tgz", "stale")
	first := workspace.build(of(lint, template))
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s", first.diagnostics(), first.printed(fetch))
	rendered := first.printed(template)
	spec.Expect(rendered).To(SatisfyAll(
		ContainSubstring("web/charts/podinfo/templates/deployment.yaml"),
		ContainSubstring("web/charts/legacy/templates/deployment.yaml"),
		ContainSubstring("helm.sh/chart: legacy-6.6.3"),
	))

	// The control: built again, nothing runs; a template changed, its
	// checks run again and nothing is fetched.
	again := workspace.build(of(lint, template))
	spec.Expect(again.ranOnAWorker()).To(BeZero(), again.ranSince(first))
	workspace.write("web/templates/a.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-changed\n  annotations:\n    revision: "+fmt.Sprintf("%q", nonce(spec))+"\n")
	changed := workspace.build(of(lint, template))
	spec.Expect(changed.outcome()).To(Equal("SUCCESS"), changed.diagnostics())
	spec.Expect(changed.ranOnAWorker()).To(Equal(2), changed.ranSince(again))

	// A lock that says another version fetches it.
	workspace.write("web/Chart.yaml", fmt.Sprintf(podinfo, "6.6.2"))
	workspace.write("web/Chart.lock", fmt.Sprintf(podinfoLocked, "6.6.2", "273ef5b670bb72000157811bac0ae2a67bb4217012d4fd2305beb8c75a3cf931"))
	relocked := workspace.build(of(template))
	spec.Expect(relocked.outcome()).To(Equal("SUCCESS"), "%s\n%s", relocked.diagnostics(), relocked.printed(fetch))
	spec.Expect(relocked.printed(template)).To(ContainSubstring("helm.sh/chart: legacy-6.6.2"))

	// A lock that is not of what the chart says is refused by Helm, as
	// `helm dependency build` refuses it.
	workspace.write("web/Chart.yaml", fmt.Sprintf(podinfo, "6.6.3"))
	stale := workspace.build(of(template))
	spec.Expect(stale.outcomeOf(fetch)).To(Equal("failed"), stale.diagnostics())
	spec.Expect(stale.printed(fetch)).To(ContainSubstring("out of sync"))
}

// Helm charts / A chart repository the grid cannot reach fails the fetch, which names it, and one it can reach is fetched from.
func TestAChartRepositoryTheGridCannotReachFailsTheFetchByName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const fetch = "//web:helm.fetch"
	workspace := spec.helmWorkspace()
	// No slot of the grid reaches prometheus-community.github.io.
	workspace.write("web/Chart.yaml", "apiVersion: v2\nname: web\nversion: 0.1.0\nicon: https://example.com/web.png\ndependencies:\n  - name: prometheus-node-exporter\n    version: 4.47.0\n    repository: https://prometheus-community.github.io/helm-charts\n")
	workspace.write("web/Chart.lock", "dependencies:\n- name: prometheus-node-exporter\n  repository: https://prometheus-community.github.io/helm-charts\n  version: 4.47.0\ndigest: sha256:4dd4d6fa61d04f9f5399895ff34a454d69425d3f8ecbb89cde56c2e64828c203\ngenerated: \"2026-12-05T07:42:06.36609+01:00\"\n")
	unreached := workspace.build(of("//web:helm.template"))
	spec.Expect(unreached.outcomeOf(fetch)).To(Equal("failed"), unreached.diagnostics())
	spec.Expect(unreached.printed(fetch)).To(ContainSubstring("prometheus-community.github.io"))

	// The control: a repository the grid reaches.
	workspace.write("web/Chart.yaml", fmt.Sprintf(podinfo, "6.6.3"))
	workspace.write("web/Chart.lock", fmt.Sprintf(podinfoLocked, "6.6.3", "a51d7e3c3c9e5406fbcfffd2ffef4a7a285db05d351609055c360e54f6f16856"))
	workspace.build(of("//web:helm.template")).succeeded()
}

// Helm charts / A chart of the repository that depends on a chart fetched from outside is handed with its remote dependency, from either an exact version or its lock.
func TestAChartOfTheRepositoryIsHandedWithWhatItsLockFetched(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const label = "//web:helm.template"
	workspace := spec.helmWorkspace()
	workspace.write("web/Chart.yaml", "apiVersion: v2\nname: web\nversion: 0.1.0\nicon: https://example.com/web.png\ndependencies:\n  - name: common\n    version: 0.2.0\n    repository: file://../common\n")
	workspace.write("common/Chart.yaml", "apiVersion: v2\nname: common\nversion: 0.2.0\ndependencies:\n  - name: podinfo\n    version: 6.7.1\n    repository: oci://ghcr.io/stefanprodan/charts\n")
	workspace.write("common/templates/_greeting.tpl", "{{- define \"common.greeting\" -}}from-common{{- end -}}\n")

	// With an exact version Helm can fetch the chart without a lock.
	exact := workspace.build(of(label))
	spec.Expect(exact.outcome()).To(Equal("SUCCESS"), "%s\n%s", exact.diagnostics(), exact.printed("//common:helm.fetch"))
	spec.Expect(exact.printed(label)).To(ContainSubstring("web/charts/common/charts/podinfo/templates/deployment.yaml"))

	// The same transitive chart is rendered when the lock supplies the version.
	workspace.write("common/Chart.lock", "dependencies:\n- name: podinfo\n  repository: oci://ghcr.io/stefanprodan/charts\n  version: 6.7.1\ndigest: sha256:032870ddb21732a4f299aef82bf3c92c4d34e656e0aa90b622973b4abe7680b3\ngenerated: \"2026-12-05T07:39:06.822244+01:00\"\n")
	served := workspace.build(of(label))
	spec.Expect(served.outcome()).To(Equal("SUCCESS"), served.diagnostics())
	spec.Expect(served.printed(label)).To(ContainSubstring("web/charts/common/charts/podinfo/templates/deployment.yaml"))
}

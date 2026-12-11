package pluginhost_test

import (
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
	"testing"
	"time"
)

func backstageFixture(t *testing.T) conformance.Fixture {
	context := &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}
	return arrangingNothing(context, conformance.Fixture{
		Name: "backstage", ABI: 37, Description: &pluginv1.DescribeResponse{Name: "backstage", CatalogInterests: []string{"**/catalog-info.yaml", "!**/node_modules/**", "!**/testdata/**"}, Interests: []string{"**/package.json", "!**/node_modules/**", "!**/testdata/**"}},
		Source: fixtureSource(t, "backstage", "valid"), Absent: files{}, Malformed: fixtureSource(t, "backstage", "malformed"), CatalogErrorCode: "INVALID_CATALOG", ErrorCode: "INVALID_ROLE", Reads: []conformance.Observation{{Import: "read", Argument: "app/package.json", Found: true}},
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Entities: []*pluginv1.Entity{
			{Ref: &typev1.EntityRef{Kind: "component", Namespace: "edge", Name: "gateway"}, Manifest: "app/catalog-info.yaml", Roots: []string{"app"}, Relations: []*pluginv1.EntityRelation{
				{Type: "ownedBy", Target: &typev1.EntityRef{Kind: "group", Namespace: "edge", Name: "team"}, InverseType: "ownerOf"},
				{Type: "partOf", Target: &typev1.EntityRef{Kind: "system", Namespace: "edge", Name: "shop"}, InverseType: "hasPart"},
			}},
			{Ref: &typev1.EntityRef{Kind: "group", Namespace: "edge", Name: "team"}, Manifest: "app/catalog-info.yaml"},
			// A Location is an entity of its file, with no source and no
			// relation: what it lists is Backstage's to read.
			{Ref: &typev1.EntityRef{Kind: "location", Namespace: "edge", Name: "app"}, Manifest: "app/catalog-info.yaml"},
		},

		// A package's lint prints each finding as ESLint's unix format
		// does, its file named whole; one beyond the package is none of it.
		Report:   &pluginv1.ReportRequest{Context: context, Root: "app", Action: "lint", Of: checkRun(1, []byte("/w/root/app/src/index.ts:3:7: 'unused' is assigned a value but never used. [Error/@typescript-eslint/no-unused-vars]\n/w/root/lib/src/a.ts:1:1: elsewhere [Error/x]\n\n2 problems\n"), nil)},
		Findings: []*typev1.Diagnostic{{RuleId: "backstage/lint", Message: "'unused' is assigned a value but never used. [Error/@typescript-eslint/no-unused-vars]", SourceLocation: &typev1.SourceLocation{Path: "app/src/index.ts", Line: 3}, Help: "Fix what ESLint reports, by the rule it names, as `backstage-cli package lint` runs it."}},
		// The source says the gateway depends on billing: the file's first
		// document gets spec.dependsOn, written bare as billing is of the
		// gateway's own namespace, and no dependencyOf, which it does not
		// state.
		Reconcile: &pluginv1.ReconcileRequest{Context: context, Root: "app", Entities: []*pluginv1.EntityDependencies{{
			Ref: &typev1.EntityRef{Kind: "component", Namespace: "edge", Name: "gateway"}, Manifest: "app/catalog-info.yaml",
			DependsOn:    []*typev1.EntityRef{{Kind: "component", Namespace: "edge", Name: "billing"}},
			DependencyOf: []*typev1.EntityRef{{Kind: "component", Namespace: "edge", Name: "portal"}},
		}}},
		Edits: []*pluginv1.Edit{{Path: "app/catalog-info.yaml", Document: 0, Keys: []string{"spec", "dependsOn"}, Values: []string{"component:billing"}}},
	})
}

func BenchmarkCatalogAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "backstage")
	source := fixtureSource(b, "backstage", "valid")
	request := &pluginv1.CatalogRequest{Root: "app", Matched: []string{"app/catalog-info.yaml"}}
	for b.Loop() {
		response := new(pluginv1.CatalogResponse)
		if _, err := plugin.Call(b.Context(), source, "Catalog", request, response); err != nil {
			b.Fatal(err)
		}
		if err := pluginhost.CheckCatalog("backstage", request.Root, response); err != nil {
			b.Fatal(err)
		}
	}
}

// Measured with `mise exec -- go test -run '^$' -bench '^BenchmarkCatalog(Analyze|Graph)$'
// -benchmem -count=3 ./build/engine/pluginhost
// ./build/engine/engine/catalog` on 2026-11-07:
// 279.5–296.2 microseconds and 825 allocations for two catalog documents,
// including real Wasm instantiation, tracked YAML parsing and host validation.
// On 2026-11-16, with `mise run go:test -- -count=1 -run '^$' -bench
// 'BenchmarkCatalogAnalyze$' -benchmem -benchtime 200x -count 3
// ./build/engine/pluginhost/` (the task prepares the Wasm modules
// the benchmark loads): main took 837 allocations for two documents; the
// Backstage plugin that reads a Location took 840 for the same two, and
// 847 to 853, in 348 to 352 microseconds, for three, the third a
// Location. The budget stands.
func TestBudgetOfCatalogAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 2800 * time.Microsecond, Allocs: 865}, BenchmarkCatalogAnalyze)
}

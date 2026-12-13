package pins_test

import (
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pins"
)

// neededPins pins go, helm, helm-diff and a Rust standard library from a
// URL, and an environment of one value, written below.
const neededPins = `[tools]
go = "1.27.3"
helm = "3.21.2"
helm-diff = { version = "3.15.11", rename_exe = "diff" }
"http:rust-std-wasm32-wasip1" = { version = "1.99.1", url = "https://example.com/std.tar.xz" }

[env]
`

// An action is given each tool the repository's environment reads where
// nothing guards the reading, and not one whose every reading is guarded
// by an {% if %} of that tool; whatever cannot be read with certainty
// gives the tool, or every tool where its name is not known.
func TestAnActionIsGivenTheToolsItsEnvironmentReads(t *testing.T) {
	for _, each := range []struct {
		name, env string
		want      []string
	}{
		{"unguarded", `HELM_PLUGINS = { value = "{{ tools['helm-diff'].path }}", tools = true }`, []string{"go", "helm-diff"}},
		{"unguarded, by a dot", `HELM_PLUGINS = { value = "{{tools.go.path}}", tools = true }`, []string{"go"}},
		{"guarded by if", `HELM_PLUGINS = { value = "{% if tools['helm-diff'] %}{{ tools['helm-diff'].path }}{% endif %}", tools = true }`, []string{"go"}},
		{"guarded by is defined", `HELM_PLUGINS = { value = "{%- if tools[\"helm-diff\"] is defined -%}{{ tools[\"helm-diff\"].path }}{%- endif -%}", tools = true }`, []string{"go"}},
		{"guarded by another tool", `HELM_PLUGINS = { value = "{% if tools['helm'] %}{{ tools['helm-diff'].path }}{% endif %}", tools = true }`, []string{"go", "helm-diff"}},
		{"in an else", `HELM_PLUGINS = { value = "{% if tools['helm-diff'] %}x{% else %}{{ tools['helm-diff'].path }}{% endif %}", tools = true }`, []string{"go", "helm-diff"}},
		{"a condition that is no guard", `HELM_PLUGINS = { value = "{% if tools['helm-diff'].path != '' %}{{ tools['helm-diff'].path }}{% endif %}", tools = true }`, []string{"go", "helm-diff"}},
		{"by a name it does not say", `HELM_PLUGINS = { value = "{% set t = 'helm-diff' %}{{ tools[t].path }}", tools = true }`, []string{"go", "helm", "helm-diff", "rust-std-wasm32-wasip1"}},
		{"not closed", `HELM_PLUGINS = { value = "{{ tools['helm-diff'].path", tools = true }`, []string{"go", "helm", "helm-diff", "rust-std-wasm32-wasip1"}},
		{"an if not ended", `HELM_PLUGINS = { value = "{% if tools['helm-diff'] %}{{ tools['helm-diff'].path }}", tools = true }`, []string{"go", "helm-diff"}},
		{"an endif too many", `HELM_PLUGINS = { value = "{% endif %}{{ tools['helm'].path }}", tools = true }`, []string{"go", "helm", "helm-diff", "rust-std-wasm32-wasip1"}},
		{"in raw", `HELM_PLUGINS = "{% raw %}{{ tools['helm-diff'].path }}{% endraw %}"`, []string{"go"}},
		{"no template", `HELM_PLUGINS = "tools['helm-diff']"`, []string{"go"}},
		{"of a tool named", `HELM_PLUGINS = { value = "{{ tools['go'].path }}", tools = true }`, []string{"go"}},
		{"in vars", "\n[vars]\nP = \"{{ tools['helm'].path }}\"", []string{"go", "helm"}},
		// This repository's own, as its mise.toml writes it.
		{"this repository's wasip1 flags", `CARGO_TARGET_WASM32_WASIP1_RUSTFLAGS = { value = "{% if tools['http:rust-std-wasm32-wasip1'] %}-L {{ tools['http:rust-std-wasm32-wasip1'].path }}/rust-std-wasm32-wasip1/lib/rustlib/wasm32-wasip1/lib -L {{ tools['http:rust-std-wasm32-wasip1'].path }}/rust-std-wasm32-wasip1/lib/rustlib/wasm32-wasip1/lib/self-contained{% endif %}", tools = true }`, []string{"go"}},
		{"this repository's wasip1 flags, unguarded", `CARGO_TARGET_WASM32_WASIP1_RUSTFLAGS = { value = "-L {{ tools['http:rust-std-wasm32-wasip1'].path }}", tools = true }`, []string{"go", "rust-std-wasm32-wasip1"}},
	} {
		t.Run(each.name, func(t *testing.T) {
			got, err := pins.Needed([]byte(neededPins+each.env+"\n"), []string{"go"})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, each.want) {
				t.Errorf("%s gave %v; want %v", each.env, got, each.want)
			}
		})
	}
}

package pluginhost

import (
	"context"
	"io"
	"testing"
)

// importing is a module that imports one thing and does nothing: a
// function of one value that answers one (kind 0), a function of two
// that answers one of 64 bits (kind 1), or a memory (kind 2).
func importing(module, field string, kind byte) []byte {
	imported := append([]byte{1, byte(len(module))}, module...)
	imported = append(append(imported, byte(len(field))), field...)
	switch kind {
	case 0, 1:
		imported = append(imported, 0, kind)
	case 2:
		imported = append(imported, 2, 0, 0)
	}
	wasm := []byte{0, 'a', 's', 'm', 1, 0, 0, 0,
		1, 12, 2, 0x60, 1, 0x7f, 1, 0x7f, 0x60, 2, 0x7f, 0x7f, 1, 0x7e,
		2, byte(len(imported))}
	return append(wasm, imported...)
}

// hostAndPlugin is a host, closed as the test ends, and the Go plugin
// loaded on it.
func hostAndPlugin(t *testing.T) (*Host, *Plugin) {
	t.Helper()
	host, module := hostAndModule(t, "go")
	plugin, err := host.Load(t.Context(), module)
	if err != nil {
		t.Fatal(err)
	}
	return host, plugin
}

// Every host's plugins run on one runtime, and a module imports nothing
// of another's instance there, whatever name it asks by: an instance has
// no name, the one a module's name section says neither, so nothing of
// it can be imported. The control: the host's own read is imported.
func TestAGuestImportsNothingOfAnotherInstance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host, plugin := hostAndPlugin(t)
	other, _, err := plugin.instantiate(ctx, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer plugin.ended(ctx, other)
	rt := host.on.rt
	instantiated := func(module, field string, kind byte) error {
		compiled, err := rt.CompileModule(ctx, importing(module, field, kind))
		if err != nil {
			return err
		}
		defer compiled.Close(ctx)
		instance, err := rt.InstantiateModule(ctx, compiled, instanceConfig(compiled))
		if err != nil {
			return err
		}
		return instance.Close(ctx)
	}
	if err := instantiated("frontseat", "read", 1); err != nil {
		t.Fatalf("the control: importing the host's read: %v", err)
	}
	for _, name := range []string{"", other.Name(), plugin.compiled.Name(), "go", "frontseat_plugin_go", "frontseat_plugin_go.wasm", "env"} {
		for _, of := range []struct {
			field string
			kind  byte
		}{{"frontseat_alloc", 0}, {"memory", 2}, {"frontseat_call", 1}} {
			if err := instantiated(name, of.field, of.kind); err == nil {
				t.Errorf("a module imported %s of %q, another's instance", of.field, name)
			}
		}
	}
	// A module that names itself is given no name either, so two
	// instances of it are made and neither can be asked for.
	named := append(importing("frontseat", "read", 1), 0, 18, 4, 'n', 'a', 'm', 'e', 0, 11, 10, 'f', 'r', 'o', 'n', 't', 's', 'e', 'a', 't', '2')
	compiled, err := rt.CompileModule(ctx, named)
	if err != nil {
		t.Fatal(err)
	}
	defer compiled.Close(ctx)
	for range 2 {
		instance, err := rt.InstantiateModule(ctx, compiled, instanceConfig(compiled))
		if err != nil {
			t.Fatalf("an instance of a module that names itself %q: %v", compiled.Name(), err)
		}
		defer instance.Close(ctx)
		if instance.Name() != "" || rt.Module(compiled.Name()) != nil {
			t.Errorf("an instance took the name %q", instance.Name())
		}
	}
}

// However a call ends, its instance has ended with it and is the host's
// no longer: one whose caller had gone, one of a method no plugin
// serves, one that read where it was given nothing to read, and one
// that answered.
func TestNothingIsLeftRunningHoweverACallEnds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	host, plugin := hostAndPlugin(t)
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := plugin.Call(gone, nil, "Describe", nil, nil); err == nil {
		t.Error("a call whose caller had gone was answered")
	}
	if _, err := plugin.Call(ctx, nil, "NoSuchMethod", nil, nil); err == nil {
		t.Error("a method no plugin serves was answered")
	}
	if _, err := plugin.Call(ctx, nil, "Analyze", nil, nil); err == nil {
		t.Error("a call that reads was answered with nothing to read")
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.live != 0 || len(host.running) != 0 || len(host.starting) != 0 {
		t.Errorf("%d instances are the host's still, %d running and %d starting", host.live, len(host.running), len(host.starting))
	}
}

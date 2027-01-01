package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/frontseat-dev/frontseat/core/plain"
	"github.com/frontseat-dev/frontseat/core/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"io"
	"slices"
	"strings"
	"sync"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// The plugin ABIs this host loads.
const (
	MinABI = 60
	MaxABI = 60
)

// memoryLimitPages bounds a module's memory, in 64 KiB pages: 256 MiB.
const memoryLimitPages = 4096

// Host loads plugins, on the runtime the process loads every plugin on
// (compilations): what is the host's own is the plugins it loaded and
// what they are running, which closing it ends, and nothing of another
// host's.
type Host struct {
	// on is the runtime the host loads on, with what it compiled.
	on *holding

	mu sync.Mutex
	// starting is what ends each instance a plugin of the host is
	// making, and running every instance one has made that has not
	// ended; live is how many there are of both, closed whether the host
	// is, and idle closed once it is and none is left.
	starting map[*context.CancelFunc]struct{}
	running  map[api.Module]context.CancelFunc
	live     int
	closed   bool
	idle     chan struct{}
}

// errClosed is a host asked for something after it was closed.
var errClosed = errors.New("the host is closed")

// New returns a host. Close it when done.
func New(context.Context) (*Host, error) {
	on, err := holder(shared())
	if err != nil {
		return nil, err
	}
	return &Host{on: on, starting: map[*context.CancelFunc]struct{}{}, running: map[api.Module]context.CancelFunc{}, idle: make(chan struct{})}, nil
}

// hostRuntime is a runtime plugins are loaded on, sharing what cache
// says is compiled, with what a plugin imports.
func hostRuntime(ctx context.Context, cache wazero.CompilationCache) (wazero.Runtime, error) {
	rt := newRuntime(ctx, cache)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("pluginhost: %w", err)
	}
	if err := serveImports(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		return nil, fmt.Errorf("pluginhost: %w", err)
	}
	return rt, nil
}

// Close ends every call of a plugin the host loaded, one that is
// starting its module too, and returns once each has ended, or ctx has:
// the host loads and answers nothing after. What its plugins were
// compiled to stays the process's, for the next host that loads them.
func (h *Host) Close(ctx context.Context) error {
	h.mu.Lock()
	first := !h.closed
	h.closed = true
	for stop := range h.starting {
		(*stop)()
	}
	// A WASI call may still be using the instance's resources. Cancel
	// execution and let the caller close its own module after it returns.
	for _, stop := range h.running {
		stop()
	}
	if first && h.live == 0 {
		close(h.idle)
	}
	h.mu.Unlock()
	select {
	case <-h.idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// left is an instance of the host's that has ended.
func (h *Host) left() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.live--
	if h.closed && h.live == 0 {
		close(h.idle)
	}
}

// isClosed is whether the host was closed.
func (h *Host) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

// Plugin is a loaded module.
type Plugin struct {
	// Description is what the module said of itself when it was loaded.
	Description *pluginv1.DescribeResponse
	// Digest is the SHA-256 of the module's bytes.
	Digest string
	// ABI is the plugin ABI the module speaks, as its export
	// frontseat_abi says: the one place it is said.
	ABI       uint32
	providers map[string]*embeddedProvider

	// host is the host that loaded the module, rt the runtime it was
	// compiled on and compiled what that runtime made of it, which is
	// the process's and outlives the plugin.
	host     *Host
	rt       wazero.Runtime
	compiled wazero.CompiledModule
	// config is what every instance of the module is made with, but
	// where it prints to standard error: made once, as the module is
	// loaded, since each of wazero's With calls copies it.
	config wazero.ModuleConfig
}

// Named is the plugin of a name among those loaded, the last loaded of
// that name: one loaded after another of its name is the one asked.
// Nil where there is none.
func Named(plugins []*Plugin, name string) *Plugin {
	for _, loaded := range slices.Backward(plugins) {
		if loaded.Description.GetName() == name {
			return loaded
		}
	}
	return nil
}

// The ABI's exports, each with the shape the ABI document gives it.
var exports = []struct {
	name            string
	params, results []api.ValueType
}{
	{"frontseat_abi", nil, []api.ValueType{api.ValueTypeI32}},
	{"frontseat_alloc", []api.ValueType{api.ValueTypeI32}, []api.ValueType{api.ValueTypeI32}},
	{"frontseat_free", []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, nil},
	{"frontseat_call", []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI64}},
}

// conforms holds a compiled module to the ABI's exports: each is there,
// with the parameters and the results the ABI gives it, and the module
// has a memory. A module is somebody else's code, so this is checked
// before any of it runs: what is called afterwards returns what the
// host reads.
func conforms(compiled wazero.CompiledModule) error {
	functions := compiled.ExportedFunctions()
	for _, want := range exports {
		got, exported := functions[want.name]
		if !exported {
			return fmt.Errorf("it exports no %s", want.name)
		}
		if !slices.Equal(got.ParamTypes(), want.params) || !slices.Equal(got.ResultTypes(), want.results) {
			return fmt.Errorf("its %s is not the ABI's: it takes %d values and returns %d, and the ABI's takes %d and returns %d", want.name, len(got.ParamTypes()), len(got.ResultTypes()), len(want.params), len(want.results))
		}
	}
	if len(compiled.ExportedMemories()) == 0 {
		return errors.New("it exports no memory")
	}
	return nil
}

// LoadAll loads modules at once, each as Load does, and returns them in
// the order given, whichever is loaded first: a later one of a name is
// the one asked (Named). One that does not load fails them all, by its own
// refusal, the first given of those that failed; the others are stopped,
// and what did load is let go of.
func (h *Host) LoadAll(ctx context.Context, modules [][]byte) ([]*Plugin, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	loaded := make([]*Plugin, len(modules))
	failures := make([]error, len(modules))
	// stopped is whether a failure is the stop and nothing else, a module
	// closed or a compile ended as the others were stopped: it is never
	// the reason given where one is not.
	stopped := make([]bool, len(modules))
	var loading sync.WaitGroup
	for i, module := range modules {
		loading.Go(func() {
			if loaded[i], failures[i] = h.Load(ctx, module); failures[i] != nil {
				stopped[i] = errors.Is(failures[i], context.Canceled)
				stop()
			}
		})
	}
	loading.Wait()
	if err := firstOf(failures, stopped); err != nil {
		for _, plugin := range loaded {
			if plugin != nil {
				_ = plugin.Close(ctx)
			}
		}
		return nil, err
	}
	return loaded, nil
}

// firstOf is the first of several errors that is not a stop, or, where
// each is, the first.
func firstOf(errs []error, stopped []bool) error {
	var first error
	for i, err := range errs {
		if err != nil && !stopped[i] {
			return err
		}
		if first == nil {
			first = err
		}
	}
	return first
}

// Load compiles a module, where the process has not, holds it to the
// ABI and asks it what it is. A module that does not export the ABI, or
// speaks one the host does not load, is refused.
func (h *Host) Load(ctx context.Context, module []byte) (*Plugin, error) {
	sum := sha256.Sum256(module)
	digest := hex.EncodeToString(sum[:])
	if h.isClosed() {
		return nil, fmt.Errorf("pluginhost: loading %s: %w", digest[:12], errClosed)
	}
	on, compiled, err := h.compile(ctx, digest, module)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: compiling %s: %w", digest[:12], err)
	}
	// Let go of however the load ends without the module loaded, a
	// panic of the module's runtime among it.
	loaded := false
	defer func() {
		if !loaded {
			on.letGo(digest, compiled)
		}
	}()
	p := &Plugin{Digest: digest, host: h, rt: on.rt, compiled: compiled.compiled, config: compiled.config}
	if err := p.asked(ctx, compiled.conforms); err != nil {
		return nil, err
	}
	if err := p.loadProviders(ctx, compiled); err != nil {
		return nil, err
	}
	on.keep(compiled)
	loaded = true
	return p, nil
}

// asked holds a module that compiled to the ABI, whose exports it has or
// has not (conforms), and has it say what it is.
func (p *Plugin) asked(ctx context.Context, conforms error) error {
	digest := p.Digest
	if conforms != nil {
		return fmt.Errorf("pluginhost: %s is not a plugin: %w", digest[:12], conforms)
	}
	instance, running, err := p.instantiate(ctx, io.Discard)
	if err != nil {
		return fmt.Errorf("pluginhost: instantiating %s: %w", digest[:12], err)
	}
	got, err := instance.ExportedFunction("frontseat_abi").Call(running)
	p.ended(ctx, instance)
	if err != nil {
		return fmt.Errorf("pluginhost: %s: %w", digest[:12], err)
	}
	if v := uint32(got[0]); v < MinABI || v > MaxABI {
		return fmt.Errorf("pluginhost: %s speaks plugin ABI %d, and this host loads %d to %d: build it against an SDK of an ABI this host loads", digest[:12], v, MinABI, MaxABI)
	}
	p.ABI = uint32(got[0])
	description := &pluginv1.DescribeResponse{}
	if _, err := p.Call(ctx, nil, "Describe", &pluginv1.DescribeRequest{}, description); err != nil {
		return err
	}
	if err := checkDescription(description); err != nil {
		return fmt.Errorf("pluginhost: %s: %w", digest[:12], err)
	}
	p.Description = description
	return nil
}

// instanceConfig is what an instance of a module is made with: no name,
// nothing kept of what it prints to standard output, and started by its
// _initialize where it exports one, as a WASI reactor is. A module that
// exports none is not asked for it: wazero would look it up on every
// instance and make an error of its absence each time.
func instanceConfig(compiled wazero.CompiledModule) wazero.ModuleConfig {
	var start []string
	if _, exported := compiled.ExportedFunctions()["_initialize"]; exported {
		start = []string{"_initialize"}
	}
	return wazero.NewModuleConfig().
		WithName("").
		WithStartFunctions(start...).
		WithStdout(io.Discard)
}

// instantiate returns an instance of the module: its own memory, with
// nothing in it of any call before. What the instance prints to
// standard error is written to stderr. Whoever is given one ends it
// (ended). The module starts under a context the host's closing ends,
// as its caller's going does, so that one that never finishes starting
// is ended by either.
func (p *Plugin) instantiate(ctx context.Context, stderr io.Writer) (api.Module, context.Context, error) {
	h := p.host
	running, stop := context.WithCancel(ctx)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		stop()
		return nil, nil, errClosed
	}
	h.live++
	h.starting[&stop] = struct{}{}
	h.mu.Unlock()
	instance, err := p.rt.InstantiateModule(running, p.compiled, p.config.WithStderr(stderr))
	h.mu.Lock()
	delete(h.starting, &stop)
	closed := h.closed
	if err == nil && !closed {
		h.running[instance] = stop
	}
	h.mu.Unlock()
	switch {
	case err != nil:
		stop()
		h.left()
		if closed {
			return nil, nil, errClosed
		}
		return nil, nil, err
	case closed:
		stop()
		_ = instance.Close(context.WithoutCancel(ctx))
		h.left()
		return nil, nil, errClosed
	}
	return instance, running, nil
}

// ended closes an instance, which is the host's no longer.
func (p *Plugin) ended(ctx context.Context, instance api.Module) {
	h := p.host
	h.mu.Lock()
	h.running[instance]()
	delete(h.running, instance)
	h.mu.Unlock()
	_ = instance.Close(context.WithoutCancel(ctx))
	h.left()
}

// printedAtMost is how much is kept of what a module printed to standard
// error: its end, where a module that trapped says why.
const printedAtMost = 8 << 10

// printed keeps the end of what a module printed to standard error.
type printed struct {
	end []byte
	cut bool
}

// Write implements io.Writer. It keeps the last printedAtMost bytes.
func (p *printed) Write(b []byte) (int, error) {
	written := len(b)
	if len(b) > printedAtMost {
		b, p.cut = b[len(b)-printedAtMost:], true
	}
	p.end = append(p.end, b...)
	if over := len(p.end) - printedAtMost; over > 0 {
		p.end, p.cut = append(p.end[:0], p.end[over:]...), true
	}
	return written, nil
}

// said is what was kept, as an error says it: text of one piece and of
// as many lines as the module printed, with nothing in it that a
// terminal acts on.
func (p *printed) said() string {
	text := plain.Shown(string(p.end))
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return "it printed nothing to standard error"
	case p.cut:
		return "the end of what it printed to standard error: " + text
	}
	return "it printed to standard error: " + text
}

// named is what the plugin is named by in what is said of a call: its
// name, or the start of its digest while it has not said its name.
func (p *Plugin) named() string {
	if name := p.Description.GetName(); name != "" {
		return name
	}
	return p.Digest[:12]
}

// Close lets go of the plugin. It holds nothing of its own: each call
// ends its own instance, and what the module was compiled to is the
// process's, kept for whoever loads it next.
func (p *Plugin) Close(context.Context) error { return nil }

// ErrUnsupported is what a plugin's answer is where the plugin does not
// serve the method: UNIMPLEMENTED, for the method's own reason (Report's
// is REPORT_NOT_SERVED, Branch's BRANCHING_STRATEGY_NOT_SERVED) or, of a
// method its SDK does not know, METHOD_NOT_SERVED. UNIMPLEMENTED
// for another reason is of what the method was asked about, which the
// plugin does not build yet, and is a failure of the call.
var ErrUnsupported = errors.New("pluginhost: the plugin does not serve the method")

// Call asks the plugin one method of the contract's PluginService and
// decodes its answer into response. While it answers, the plugin reads
// through src, and Call returns everything it read: what the answer
// depends on.
//
// Each call is made on an instance of its own. Nothing a call leaves is
// there for the next, so an answer depends on the request and on what
// was read and on nothing else; calls do not wait for each other; and a
// call whose caller has gone ends alone, the plugin still answering.
//
// A call that does not end in an answer says which of three things
// happened: its caller gave it up, the host could not serve what the
// plugin read, or the module trapped, which is a bug in the module and
// is said with what the module printed to standard error.
func (p *Plugin) Call(ctx context.Context, src Source, method string, request, response proto.Message) (reads []Read, err error) {
	reads, _, err = p.CallWritten(ctx, src, method, request, response)
	return reads, err
}

// CallWritten is Call, and returns the answer too as the module wrote
// it, which response was decoded from: bytes of the host's own, which
// whoever keeps the answer keeps as they are, rather than encoding again
// what was just decoded.
func (p *Plugin) CallWritten(ctx context.Context, src Source, method string, request, response proto.Message) (reads []Read, written []byte, err error) {
	if telemetry.Tracer(ctx) != nil {
		traced, span := telemetry.Start(ctx, "plugin", attribute.String("plugin", p.Description.GetName()), attribute.String("method", method))
		ctx = traced
		defer func() {
			span.SetAttributes(attribute.Int("reads", len(reads)))
			telemetry.End(span, err)
		}()
	}
	unanswered := func(format string, args ...any) error {
		return fmt.Errorf("pluginhost: plugin %s: %s: %w", p.named(), method, fmt.Errorf(format, args...))
	}
	envelope, err := enveloped(method, request)
	if err != nil {
		return nil, nil, unanswered("%w", err)
	}
	state := &callState{source: src}
	if method == "Analyze" || method == "Plan" || method == "Shared" || method == "Arrange" {
		state.metadataPlugin = p
	}
	if method == "Analyze" || method == "Plan" {
		state.plugin = p
	}
	ctx = context.WithValue(ctx, callKey{}, state)

	stderr := &state.stderr
	// A module is ended where its caller has gone, and is told nothing
	// of a read the host could not serve: neither is the module's bug,
	// whatever the module did after. This holds of every step a module
	// runs in: where it starts, where it gives memory and where it
	// answers.
	stopped := func(err error) error {
		switch {
		case p.host.isClosed():
			return unanswered("%w", errClosed)
		case ctx.Err() != nil:
			return unanswered("its caller gave the call up: %w", context.Cause(ctx))
		case state.err != nil:
			return unanswered("the host could not serve what the plugin read: %w", state.err)
		}
		return unanswered("the module trapped, which is a bug in the plugin: %w; %s", err, stderr.said())
	}
	instance, running, err := p.instantiate(ctx, stderr)
	if err != nil {
		return nil, nil, stopped(err)
	}
	ctx = running
	defer p.ended(ctx, instance)
	alloc, free, call := instance.ExportedFunction("frontseat_alloc"), instance.ExportedFunction("frontseat_free"), instance.ExportedFunction("frontseat_call")
	// What the module reads through the host is written into memory it
	// gives by the same function. It runs as it gives memory for the call
	// itself, so a read it makes then is within, as one made while
	// another read's answer is written is (callState).
	state.alloc = alloc
	state.inImport++
	ptr, err := writeInto(ctx, instance, alloc, state.stack[:], envelope)
	state.inImport--
	switch {
	case errors.Is(err, errNoMemory):
		return nil, nil, unanswered("%w", err)
	case err != nil:
		return nil, nil, stopped(err)
	}
	// On the call's own stack, as writeInto calls: the module's
	// functions take two values and answer one at most.
	stack := state.stack[:]
	stack[0], stack[1] = uint64(ptr), uint64(len(envelope))
	err = call.CallWithStack(ctx, stack)
	if err != nil || ctx.Err() != nil || state.err != nil {
		return nil, nil, stopped(err)
	}
	packed := stack[0]
	stack[0], stack[1] = uint64(ptr), uint64(len(envelope))
	_ = free.CallWithStack(ctx, stack)
	rptr, rsize := uint32(packed>>32), uint32(packed)
	raw, ok := instance.Memory().Read(rptr, rsize)
	if !ok {
		return nil, nil, unanswered("the module answered outside its memory")
	}
	reply := &pluginv1.Reply{}
	if err := proto.Unmarshal(raw, reply); err != nil {
		return nil, nil, unanswered("%w", err)
	}
	switch r := reply.GetResult().(type) {
	case *pluginv1.Reply_Response:
		if err := proto.Unmarshal(r.Response, response); err != nil {
			return nil, nil, unanswered("%w", err)
		}
		// The answer's bytes were copied out of the module's memory as
		// the reply was decoded: they are the host's.
		return state.reads, r.Response, nil
	case *pluginv1.Reply_Error:
		failure, err := readError(p.Description.GetName(), r.Error)
		if err != nil {
			return nil, nil, unanswered("%w", err)
		}
		failure.method = method
		return nil, nil, failure
	default:
		return nil, nil, unanswered("the module answered nothing")
	}
}

// enveloped is a call as the module is given it: the Call message that
// names its method and carries its request, written once into a buffer
// of its size rather than the request marshalled and then copied into
// the message. As the message is marshalled, a field that holds nothing
// is left out.
func enveloped(method string, request proto.Message) ([]byte, error) {
	size := proto.Size(request)
	length := 0
	if method != "" {
		length += protowire.SizeTag(1) + protowire.SizeBytes(len(method))
	}
	if size > 0 {
		length += protowire.SizeTag(2) + protowire.SizeBytes(size)
	}
	envelope := make([]byte, 0, length)
	if method != "" {
		envelope = protowire.AppendTag(envelope, 1, protowire.BytesType)
		envelope = protowire.AppendString(envelope, method)
	}
	if size == 0 {
		return envelope, nil
	}
	envelope = protowire.AppendTag(envelope, 2, protowire.BytesType)
	envelope = protowire.AppendVarint(envelope, uint64(size))
	at := len(envelope)
	envelope, err := proto.MarshalOptions{UseCachedSize: true}.MarshalAppend(envelope, request)
	if err != nil {
		return nil, err
	}
	if len(envelope)-at != size {
		return nil, fmt.Errorf("the request was %d bytes as written, and %d as measured", len(envelope)-at, size)
	}
	return envelope, nil
}

// errNoMemory is a module that ran and gave nothing to write a call
// into.
var errNoMemory = errors.New("the module gave no memory to write to")

// The module's function is called on stack, which its caller holds, so
// that no call of it allocates what it is given and what it answers.
func writeInto(ctx context.Context, m api.Module, alloc api.Function, stack []uint64, b []byte) (uint32, error) {
	if len(b) == 0 {
		return 0, nil
	}
	stack[0] = uint64(len(b))
	if err := alloc.CallWithStack(ctx, stack[:1]); err != nil {
		return 0, err
	}
	ptr := uint32(stack[0])
	if ptr == 0 || !m.Memory().Write(ptr, b) {
		return 0, errNoMemory
	}
	return ptr, nil
}

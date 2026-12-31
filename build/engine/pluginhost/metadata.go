package pluginhost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

type providerModule struct {
	rt       wazero.Runtime
	compiled wazero.CompiledModule
}

type embeddedProvider struct {
	*providerModule
	mu      sync.Mutex
	answers map[string][]byte
	size    int
}

func (p *Plugin) loadProviders(ctx context.Context, outer *held) error {
	for _, q := range p.Description.Metadata {
		if q.Embedded == "" || p.providers[q.Embedded] != nil {
			continue
		}
		if p.providers == nil {
			p.providers = make(map[string]*embeddedProvider)
		}
		if mod, ok := outer.providers.Load(q.Embedded); ok {
			p.providers[q.Embedded] = &embeddedProvider{providerModule: mod.(*providerModule)}
			continue
		}
		var code []byte
		for _, section := range p.compiled.CustomSections() {
			if section.Name() != "frontseat.metadata."+q.Embedded {
				continue
			}
			if code != nil {
				return fmt.Errorf("plugin %s has duplicate metadata section %q", p.Description.Name, q.Embedded)
			}
			code = section.Data()
		}
		if code == nil {
			return fmt.Errorf("plugin %s lacks metadata section %q", p.Description.Name, q.Embedded)
		}
		mod, err := p.host.compileProvider(ctx, code)
		if err != nil {
			return fmt.Errorf("loading metadata provider %s: %w", q.Embedded, err)
		}
		outer.providers.Store(q.Embedded, mod)
		p.providers[q.Embedded] = &embeddedProvider{providerModule: mod}
	}
	return nil
}

func (h *Host) compileProvider(ctx context.Context, code []byte) (*providerModule, error) {
	digest := fmt.Sprintf("%x", sha256.Sum256(code))
	on, held, err := h.compile(ctx, digest, code)
	if err != nil {
		return nil, err
	}
	c := held.compiled
	for _, f := range c.ImportedFunctions() {
		module, _, _ := f.Import()
		if module != wasi_snapshot_preview1.ModuleName {
			on.letGo(digest, held)
			return nil, fmt.Errorf("metadata provider imports %q outside WASI", module)
		}
	}
	start := c.ExportedFunctions()["_start"]
	if start == nil || len(start.ParamTypes()) != 0 || len(start.ResultTypes()) != 0 || len(c.ImportedMemories()) != 0 || c.ExportedMemories()["memory"] == nil {
		on.letGo(digest, held)
		return nil, fmt.Errorf("metadata provider must be a WASI command with its own memory and _start()")
	}
	on.keep(held)
	return &providerModule{rt: on.rt, compiled: c}, nil
}

var errMetadataOverflow = errors.New("output exceeds 4 MiB")

type metadataOutput struct {
	buf      bytes.Buffer
	overflow bool
}

func (w *metadataOutput) Write(data []byte) (int, error) {
	if len(data) > ReadAtMost+4-w.buf.Len() {
		w.overflow = true
		return 0, io.ErrShortWrite
	}
	return w.buf.Write(data)
}

// runProvider passes a framed batch on stdin. No filesystem,
// environment or repository imports are available. Only excerpt calls get arguments.
func (p *Plugin) runProvider(ctx context.Context, name string, input []byte, args ...string) ([]byte, error) {
	provider := p.providers[name]
	if provider == nil {
		return nil, fmt.Errorf("unknown embedded metadata provider %q", name)
	}
	if len(input) > ReadAtMost+4 {
		return nil, fmt.Errorf("metadata provider %s input exceeds 4 MiB", name)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var stderr printed
	var stdout metadataOutput
	call := Plugin{host: p.host, rt: provider.rt, compiled: provider.compiled}
	call.config = wazero.NewModuleConfig().WithName("").WithStartFunctions().WithStdin(bytes.NewReader(input)).WithStdout(&stdout).WithArgs(args...)
	instance, running, err := call.instantiate(ctx, &stderr)
	if err != nil {
		return nil, fmt.Errorf("starting metadata provider %s: %w", name, err)
	}
	defer call.ended(ctx, instance)
	_, err = instance.ExportedFunction("_start").Call(running)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if p.host.isClosed() {
		return nil, errClosed
	}
	if stdout.overflow {
		return nil, fmt.Errorf("metadata provider %s: %w", name, errMetadataOverflow)
	}
	var exit *sys.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 0) {
		return nil, fmt.Errorf("metadata provider %s: %w, %s", name, err, stderr.said())
	}
	return stdout.buf.Bytes(), nil
}

func (p *Plugin) embeddedFor(file string) string {
	for _, provider := range p.Description.Metadata {
		if provider.Filename == path.Base(file) {
			return provider.Embedded
		}
	}
	return ""
}

// WarmMetadata groups cold reads from a single repository. No result
// can be used without observing the exact file in the requesting call.
// A change between these two reads is a miss, never a stale answer.
func (p *Plugin) WarmMetadata(ctx context.Context, src Source, name string, files []string) error {
	e := p.providers[name]
	if e == nil {
		return fmt.Errorf("undeclared metadata provider %q", name)
	}
	var batch providerBatch
	for _, file := range files {
		content, found, err := src.Read(ctx, file)
		if err != nil {
			return err
		}
		if !found || len(content) > ReadAtMost {
			continue
		}
		digest := was("read", file, content, true).Digest
		if _, ok := e.cached(digest); ok {
			continue
		}
		if batch.full(content) {
			if err := p.warmBatch(ctx, name, batch.files); err != nil {
				return err
			}
			batch = providerBatch{}
		}
		batch.add(digest, content)
	}
	if len(batch.files) == 0 {
		return nil
	}
	return p.warmBatch(ctx, name, batch.files)
}

// A provider can expand its input. Keep each invocation bounded without
// rejecting a valid manifest because of the other replies in its batch.
func (p *Plugin) warmBatch(ctx context.Context, name string, batch []manifestInput) error {
	_, err := p.parseBatch(ctx, name, batch)
	if len(batch) < 2 || !errors.Is(err, errMetadataOverflow) {
		return err
	}
	mid := len(batch) / 2
	if err := p.warmBatch(ctx, name, batch[:mid]); err != nil {
		return err
	}
	return p.warmBatch(ctx, name, batch[mid:])
}

// Each input has a four-byte length prefix. The caller handles individual
// files too large for the provider before adding them.
type providerBatch struct {
	files []manifestInput
	size  int
}

func (b *providerBatch) full(content []byte) bool {
	return len(b.files) >= 512 || b.size+len(content) > ReadAtMost
}

func (b *providerBatch) add(digest string, content []byte) {
	b.files = append(b.files, manifestInput{digest, content})
	b.size += len(content) + 4
}

type manifestInput struct {
	digest  string
	content []byte
}

func (e *embeddedProvider) cached(digest string) ([]byte, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out, ok := e.answers[digest]
	return out, ok
}

func (p *Plugin) resolveMetadata(ctx context.Context, name, digest string, input []byte) ([]byte, error) {
	e := p.providers[name]
	if e == nil {
		return nil, fmt.Errorf("undeclared metadata provider %q", name)
	}
	if out, ok := e.cached(digest); ok {
		return out, nil
	}
	return p.parseBatch(ctx, name, []manifestInput{{digest, input}})
}

// Validate the entire response before publishing any individual result.
// The first result also serves a single on-demand lookup.
func (p *Plugin) parseBatch(ctx context.Context, name string, batch []manifestInput) ([]byte, error) {
	answers, err := p.providerReplies(ctx, name, batch)
	if err != nil {
		return nil, err
	}
	e := p.providers[name]
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, q := range batch {
		if _, ok := e.answers[q.digest]; ok {
			continue
		}
		if e.answers == nil || len(e.answers) >= 8192 || e.size+len(answers[i]) > 16<<20 {
			e.answers = make(map[string][]byte)
			e.size = 0
		}
		e.answers[q.digest] = answers[i]
		e.size += len(answers[i])
	}
	return answers[0], nil
}

// providerReplies validates all frames before either caller publishes results.
func (p *Plugin) providerReplies(ctx context.Context, name string, batch []manifestInput, args ...string) ([][]byte, error) {
	var input []byte
	for _, f := range batch {
		input = binary.LittleEndian.AppendUint32(input, uint32(len(f.content)))
		input = append(input, f.content...)
	}
	output, err := p.runProvider(ctx, name, input, args...)
	if err != nil {
		return nil, err
	}
	answers := make([][]byte, len(batch))
	for i := range answers {
		if len(output) < 4 {
			return nil, fmt.Errorf("metadata provider %s omitted reply %d", name, i+1)
		}
		n := int(binary.LittleEndian.Uint32(output))
		output = output[4:]
		if n < 0 || n > len(output) || n > ReadAtMost {
			return nil, fmt.Errorf("invalid reply %d from metadata provider %s", i+1, name)
		}
		answers[i] = bytes.Clone(output[:n])
		output = output[n:]
	}
	if len(output) > 0 {
		return nil, fmt.Errorf("metadata provider %s returned trailing data", name)
	}
	return answers, nil
}

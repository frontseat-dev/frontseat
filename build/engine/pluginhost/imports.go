package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"strings"
	"sync"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"google.golang.org/protobuf/proto"
)

// Source is what a plugin may read while it answers: the contract's
// HostService, answered out of a repository as it stood at one moment.
type Source interface {
	// Read returns a file of the repository, and whether it is there.
	Read(ctx context.Context, path string) ([]byte, bool, error)
	// Glob returns repository-relative files beneath a literal directory,
	// matching patterns relative to that directory, sorted. The patterns
	// are the host's: Glob neither changes them nor keeps them once it
	// returns.
	Glob(ctx context.Context, directory string, patterns []string) ([]string, error)
}

// ReadAtMost is the most bytes of a file a plugin may take: a file
// larger is answered too large, with none of its content.
const ReadAtMost = 4 << 20

// Read is one thing a plugin read through the host during a call.
type Read struct {
	// Import is the import it came through: "read", "metadata" or "glob".
	Import string
	// Argument is what was asked for: a path, or the patterns with a NUL
	// between them.
	Argument string
	// Directory is the literal directory of a glob or the plugin for metadata.
	Directory string
	// Found is whether there was anything there.
	Found bool
	// Digest is the SHA-256 of what was returned: a file's bytes, or the
	// matched paths with a NUL between them.
	Digest string
}

// Known is a repository asked what its files hold without their being
// read where that is known already.
type Known interface {
	// Digest returns the SHA-256 of a file's bytes, and whether the file
	// is there.
	Digest(ctx context.Context, path string) (string, bool, error)
	// Glob has the same directory and pattern semantics as Source.Glob.
	Glob(ctx context.Context, directory string, patterns []string) ([]string, error)
}

// Same reports whether a repository holds what a call read of it: each
// file read is there or not as it was and holds what it held, and each
// set of patterns matches the files it matched. A plugin answers from
// its request and what it read, so where this holds, what it answered
// then is what it would answer now.
func Same(ctx context.Context, repository Known, reads []Read) (bool, error) {
	for _, read := range reads {
		now, err := Observe(ctx, repository, read)
		if err != nil {
			return false, err
		}
		if now != read {
			return false, nil
		}
	}
	return true, nil
}

// MetadataSource exposes only finished results of the named plugin.
type MetadataSource interface {
	Metadata(plugin, path string) ([]byte, bool)
}

func metadataRead(plugin, path string, content []byte, found bool) Read {
	r := was("metadata", path, content, found)
	r.Directory = plugin
	return r
}

// Observe evaluates one recorded input using the same rules as Same.
func Observe(ctx context.Context, repository Known, read Read) (Read, error) {
	now := Read{Import: read.Import, Argument: read.Argument}
	switch read.Import {
	case "metadata":
		source, ok := repository.(MetadataSource)
		if !ok {
			return Read{}, fmt.Errorf("metadata unavailable for %s", read.Argument)
		}
		data, found := source.Metadata(read.Directory, read.Argument)
		return metadataRead(read.Directory, read.Argument, data, found), nil
	case "read":
		digest, found, err := repository.Digest(ctx, read.Argument)
		if err != nil {
			return Read{}, err
		}
		now.Found, now.Digest = found, digest
		if !found {
			now.Digest = ""
		}
	case "glob":
		paths, err := repository.Glob(ctx, read.Directory, strings.Split(read.Argument, between))
		if err != nil {
			return Read{}, err
		}
		now = globbed(read.Directory, read.Argument, paths)
	default:
		return Read{}, fmt.Errorf("pluginhost: a call read through %q, which is no import", read.Import)
	}
	return now, nil
}

// Recorder is a repository read through, with everything read of it
// noted as a plugin's reads are: what a host reads for itself, and
// keeps the outcome of for as long as Same holds.
type Recorder struct {
	// Source is what is read.
	Source Source

	mu    sync.Mutex
	reads []Read
}

var _ Source = (*Recorder)(nil)

// Read implements Source.
func (r *Recorder) Read(ctx context.Context, path string) ([]byte, bool, error) {
	content, found, err := r.Source.Read(ctx, path)
	if err != nil {
		return nil, false, err
	}
	r.note(was("read", path, content, found))
	return content, found, nil
}

// Glob implements Source.
func (r *Recorder) Glob(ctx context.Context, directory string, patterns []string) ([]string, error) {
	paths, err := r.Source.Glob(ctx, directory, patterns)
	if err != nil {
		return nil, err
	}
	r.note(globbed(directory, strings.Join(patterns, between), paths))
	return paths, nil
}

func (r *Recorder) note(read Read) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = append(r.reads, read)
}

// Reads returns everything read so far.
func (r *Recorder) Reads() []Read {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Read(nil), r.reads...)
}

// between is what stands between the patterns, and between the paths,
// of one thing read: the one byte no file's name holds, so that no list
// is recorded as another is.
const between = "\x00"

// was is one thing read, as it is recorded.
func was(imp, argument string, content []byte, found bool) Read {
	r := Read{Import: imp, Argument: argument, Found: found}
	if found {
		sum := sha256.Sum256(content)
		r.Digest = hex.EncodeToString(sum[:])
	}
	return r
}

// globbed is one listing, as it is recorded: the patterns it was asked
// with beneath a literal directory, joined as a read's argument holds
// them, and the paths they selected. A listing is always found, of no
// paths where none matched.
func globbed(directory, patterns string, paths []string) Read {
	// The paths with a NUL between them, written once into a buffer of
	// their size and hashed, rather than joined and then copied.
	size := 0
	for _, at := range paths {
		size += len(at) + len(between)
	}
	listing := make([]byte, 0, size)
	for i, at := range paths {
		if i > 0 {
			listing = append(listing, between...)
		}
		listing = append(listing, at...)
	}
	sum := sha256.Sum256(listing)
	return Read{Import: "glob", Argument: patterns, Directory: directory, Found: true, Digest: hex.EncodeToString(sum[:])}
}

type callKey struct{}

// callState is one call's source and what was read from it, the
// module's function that gives memory, which an answer is written into,
// the stack the call's own functions are called on, and what an import
// asks and is answered with (own). An import is entered within another
// where the module's frontseat_alloc reads as it gives room for the
// other's answer: own is the outermost's alone, and an import within it
// is given an exchange and a frontseat_alloc of its own, so that nothing
// the outer one is answering is written over (inImport counts them).
type callState struct {
	stderr         printed
	metadataPlugin *Plugin
	inherited      map[Read]bool
	plugin         *Plugin
	source         Source
	reads          []Read
	err            error
	alloc          api.Function
	stack          [2]uint64
	inImport       int
	own            exchange
}

// exchange is what one import asks the host and is answered, the bytes
// the answer is written as, and the stack the module's frontseat_alloc
// is called on to give room for them, each made anew by the import that
// uses it.
type exchange struct {
	readRequest  pluginv1.ReadRequest
	readResponse pluginv1.ReadResponse
	globRequest  pluginv1.GlobRequest
	globResponse pluginv1.GlobResponse
	answer       []byte
	given        [1]uint64
}

// readsAtFirst is how many reads a call is given room for when it reads
// first: most read a few files and list once.
const readsAtFirst = 4

func (s *callState) record(imp, argument string, content []byte, found bool) {
	s.note(was(imp, argument, content, found))
}

func (s *callState) note(read Read) {
	if s.reads == nil {
		s.reads = make([]Read, 0, readsAtFirst)
	}
	s.reads = append(s.reads, read)
}

var errNoSource = errors.New("the plugin read the repository in a call that is given none")

// serveImports exports the contract's HostService to modules, as the
// imports of the module "frontseat".
func serveImports(ctx context.Context, rt wazero.Runtime) error {
	b := rt.NewHostModuleBuilder("frontseat")
	serve := func(name string, request func(*exchange) proto.Message, answer func(context.Context, *callState, *exchange, proto.Message) (proto.Message, error)) {
		b.NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(func(ctx context.Context, m api.Module, stack []uint64) {
			ptr, size := uint32(stack[0]), uint32(stack[1])
			stack[0] = 0
			state, ok := ctx.Value(callKey{}).(*callState)
			if !ok || state.err != nil {
				return
			}
			if state.source == nil {
				state.err = errNoSource
				return
			}
			raw, ok := m.Memory().Read(ptr, size)
			if !ok {
				state.err = errors.New("the plugin asked from outside its memory")
				return
			}
			// Looked up once a call, by Call; a module that reads as it
			// starts, before that, has it looked up here, and so does an
			// import within another, whose frontseat_alloc is running.
			x, alloc := &state.own, state.alloc
			state.inImport++
			defer func() { state.inImport-- }()
			if state.inImport > 1 {
				x, alloc = &exchange{}, nil
			}
			if alloc == nil {
				alloc = m.ExportedFunction("frontseat_alloc")
			}
			req := request(x)
			if state.err = proto.Unmarshal(raw, req); state.err != nil {
				return
			}
			resp, err := answer(ctx, state, x, req)
			if err != nil {
				state.err = err
				return
			}
			out, err := proto.MarshalOptions{}.MarshalAppend(x.answer[:0], resp)
			if err != nil {
				state.err = err
				return
			}
			x.answer = out
			if len(out) == 0 {
				return
			}
			rptr, err := writeInto(ctx, m, alloc, x.given[:], out)
			if err != nil {
				state.err = err
				return
			}
			stack[0] = uint64(rptr)<<32 | uint64(len(out))
		}), []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI64}).Export(name)
	}

	serve("compute", func(*exchange) proto.Message { return &pluginv1.ComputeRequest{} },
		func(ctx context.Context, s *callState, _ *exchange, m proto.Message) (proto.Message, error) {
			return s.compute(ctx, m.(*pluginv1.ComputeRequest).Key)
		})
	serve("read", func(x *exchange) proto.Message { return &x.readRequest },
		func(ctx context.Context, s *callState, x *exchange, m proto.Message) (proto.Message, error) {
			req := m.(*pluginv1.ReadRequest)
			most := int(req.GetMostBytes())
			switch {
			case most == 0:
				most = ReadAtMost
			case most > ReadAtMost:
				return nil, fmt.Errorf("a read asks for %d bytes, more than the %d a plugin may take", most, ReadAtMost)
			}
			var content []byte
			var found bool
			var provider string
			if req.GetMetadata() {
				if s.metadataPlugin == nil {
					return nil, fmt.Errorf("metadata is only available during Analyze, Plan, Shared and Arrange")
				}
				provider = s.metadataPlugin.embeddedFor(req.Path)
			}
			if req.GetMetadata() && provider == "" {
				source, ok := s.source.(MetadataSource)
				if !ok {
					return nil, fmt.Errorf("metadata unavailable for %s", req.Path)
				}
				name := s.metadataPlugin.Description.Name
				content, found = source.Metadata(name, req.Path)
				s.note(metadataRead(name, req.Path, content, found))
			} else {
				var err error
				content, found, err = s.source.Read(ctx, req.Path)
				if err != nil {
					return nil, err
				}
				read := was("read", req.Path, content, found)
				s.note(read)
				if provider != "" && found && len(content) <= ReadAtMost {
					content, err = s.metadataPlugin.resolveMetadata(ctx, provider, read.Digest, content)
					if err != nil {
						return nil, fmt.Errorf("%s: %w", req.Path, err)
					}
				}
			}
			// What is larger than the plugin takes is said to be, and not
			// copied into the module, whose memory it could fill.
			answer := &x.readResponse
			answer.Reset()
			if len(content) > most {
				answer.Found, answer.TooLarge = true, true
				return answer, nil
			}
			answer.Found, answer.Content = found, content
			return answer, nil
		})
	serve("glob", func(x *exchange) proto.Message { return &x.globRequest },
		func(ctx context.Context, s *callState, x *exchange, m proto.Message) (proto.Message, error) {
			req := m.(*pluginv1.GlobRequest)
			if req.GetDirectory() != "" && !pattern.Local(req.GetDirectory()) {
				return nil, fmt.Errorf("glob directory %q leaves the repository", req.GetDirectory())
			}
			// A pattern the contract's language leaves out selects
			// nothing, and is not asked of the source.
			paths, err := s.source.Glob(ctx, req.GetDirectory(), pattern.Spelling(req.GetPatterns()))
			if err != nil {
				return nil, err
			}
			s.note(globbed(req.GetDirectory(), strings.Join(req.GetPatterns(), between), paths))
			answer := &x.globResponse
			answer.Reset()
			answer.Paths = paths
			return answer, nil
		})
	_, err := b.Instantiate(ctx)
	return err
}

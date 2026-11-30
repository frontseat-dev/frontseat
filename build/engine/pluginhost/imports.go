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
	// matching patterns relative to that directory, sorted.
	Glob(ctx context.Context, directory string, patterns []string) ([]string, error)
}

// ReadAtMost is the most bytes of a file a plugin may take: a file
// larger is answered too large, with none of its content.
const ReadAtMost = 4 << 20

// Read is one thing a plugin read through the host during a call.
type Read struct {
	// Import is the import it came through: "read" or "glob".
	Import string
	// Argument is what was asked for: a path, or the patterns with a NUL
	// between them.
	Argument string
	// Directory is the literal directory of a glob, empty for the root.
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
		now := Read{Import: read.Import, Argument: read.Argument}
		switch read.Import {
		case "read":
			digest, found, err := repository.Digest(ctx, read.Argument)
			if err != nil {
				return false, err
			}
			now.Found, now.Digest = found, digest
			if !found {
				now.Digest = ""
			}
		case "glob":
			paths, err := repository.Glob(ctx, read.Directory, strings.Split(read.Argument, between))
			if err != nil {
				return false, err
			}
			now = globbed(read.Directory, read.Argument, paths)
		default:
			return false, fmt.Errorf("pluginhost: a call read through %q, which is no import", read.Import)
		}
		if now != read {
			return false, nil
		}
	}
	return true, nil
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
	read := was("glob", patterns, []byte(strings.Join(paths, between)), true)
	read.Directory = directory
	return read
}

type callKey struct{}

// callState is one call's source and what was read from it.
type callState struct {
	source Source
	reads  []Read
	err    error
	// named are the files evaluations left that a Plan request names,
	// by their sha256, and left what they hold: nil in any other call,
	// which reads none.
	named map[string]bool
	left  Evaluations
}

// Evaluations is what evaluations left, by the sha256 the grid keeps each
// file by: what a plugin reads while it answers Plan
// (HostService.ReadEvaluation), and only then.
type Evaluations interface {
	// Evaluation returns the file an evaluation left of a digest, and
	// whether there is one.
	Evaluation(sha256 string) ([]byte, bool)
}

func (s *callState) record(imp, argument string, content []byte, found bool) {
	s.reads = append(s.reads, was(imp, argument, content, found))
}

var errNoSource = errors.New("the plugin read the repository in a call that is given none")

// serveImports exports the contract's HostService to modules, as the
// imports of the module "frontseat".
func serveImports(ctx context.Context, rt wazero.Runtime) error {
	b := rt.NewHostModuleBuilder("frontseat")
	serve := func(name string, request func() proto.Message, answer func(context.Context, *callState, proto.Message) (proto.Message, error)) {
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
			req := request()
			if state.err = proto.Unmarshal(raw, req); state.err != nil {
				return
			}
			resp, err := answer(ctx, state, req)
			if err != nil {
				state.err = err
				return
			}
			out, err := proto.Marshal(resp)
			if err != nil {
				state.err = err
				return
			}
			if len(out) == 0 {
				return
			}
			rptr, err := writeInto(ctx, m, m.ExportedFunction("frontseat_alloc"), out)
			if err != nil {
				state.err = err
				return
			}
			stack[0] = uint64(rptr)<<32 | uint64(len(out))
		}), []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI64}).Export(name)
	}

	serve("read", func() proto.Message { return &pluginv1.ReadRequest{} },
		func(ctx context.Context, s *callState, m proto.Message) (proto.Message, error) {
			req := m.(*pluginv1.ReadRequest)
			most := int(req.GetMostBytes())
			switch {
			case most == 0:
				most = ReadAtMost
			case most > ReadAtMost:
				return nil, fmt.Errorf("a read asks for %d bytes, more than the %d a plugin may take", most, ReadAtMost)
			}
			content, found, err := s.source.Read(ctx, req.GetPath())
			if err != nil {
				return nil, err
			}
			s.record("read", req.GetPath(), content, found)
			// What is larger than the plugin takes is said to be, and not
			// copied into the module, whose memory it could fill.
			if len(content) > most {
				return &pluginv1.ReadResponse{Found: true, TooLarge: true}, nil
			}
			return &pluginv1.ReadResponse{Found: found, Content: content}, nil
		})
	serve("glob", func() proto.Message { return &pluginv1.GlobRequest{} },
		func(ctx context.Context, s *callState, m proto.Message) (proto.Message, error) {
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
			s.reads = append(s.reads, globbed(req.GetDirectory(), strings.Join(req.GetPatterns(), between), paths))
			return &pluginv1.GlobResponse{Paths: paths}, nil
		})
	serve("readevaluation", func() proto.Message { return &pluginv1.ReadEvaluationRequest{} },
		func(_ context.Context, s *callState, m proto.Message) (proto.Message, error) {
			req := m.(*pluginv1.ReadEvaluationRequest)
			return readEvaluation(s, req)
		})
	_, err := b.Instantiate(ctx)
	return err
}

// readEvaluation answers a run of a file an evaluation left: only while a
// plugin answers Plan, and only of a file its request names, at most
// EvaluationReadAtMost bytes at once of a file of at most
// EvaluationAtMost. What it reads is the request's, by its digest, so it
// is not noted as a read of the repository: the answer is kept by the
// request.
func readEvaluation(s *callState, req *pluginv1.ReadEvaluationRequest) (*pluginv1.ReadEvaluationResponse, error) {
	if s.named == nil {
		return nil, errors.New("the plugin read what an evaluation left outside Plan, which alone is given it")
	}
	if !s.named[req.GetSha256()] {
		return nil, fmt.Errorf("the plugin read what an evaluation left by %.64q, which its Plan request does not name", req.GetSha256())
	}
	length := int(req.GetLength())
	switch {
	case length == 0:
		length = EvaluationReadAtMost
	case length > EvaluationReadAtMost:
		return nil, fmt.Errorf("a read of what an evaluation left asks for %d bytes, more than the %d a plugin may take at once", length, EvaluationReadAtMost)
	}
	var content []byte
	found := false
	if s.left != nil {
		content, found = s.left.Evaluation(req.GetSha256())
	}
	switch {
	case !found:
		return nil, fmt.Errorf("the host does not hold what the evaluation of %s left", req.GetSha256())
	case len(content) > EvaluationAtMost:
		return nil, fmt.Errorf("what the evaluation of %s left is %d bytes, more than the %d a plugin reads", req.GetSha256(), len(content), EvaluationAtMost)
	}
	offset := req.GetOffset()
	if offset >= uint64(len(content)) {
		return &pluginv1.ReadEvaluationResponse{}, nil
	}
	end := min(uint64(len(content)), offset+uint64(length))
	return &pluginv1.ReadEvaluationResponse{Content: content[offset:end]}, nil
}

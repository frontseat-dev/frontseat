package action

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"github.com/buildbarn/bb-remote-execution/pkg/runner"
)

type workerFixture struct {
	dir        *Directory
	base, root string
}

func newWorkerFixture(t testing.TB) workerFixture {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dir.Close() })
	return workerFixture{dir, base, root}
}

func (w workerFixture) run(ctx context.Context, command string) (*pb.RunResponse, error) {
	return w.runProgram(ctx, "/bin/sh", command)
}

func (w workerFixture) runProgram(ctx context.Context, program, command string) (*pb.RunResponse, error) {
	word := runner.NewPlainStringTemplate
	return w.dir.Runner().Run(ctx, &pb.RunRequest{
		InputRootDirectory: "root", StdoutPath: "out", StderrPath: "err",
		Arguments:            []*pb.StringTemplate{word(program), word("-ec"), word(command)},
		EnvironmentVariables: map[string]*pb.StringTemplate{"PATH": word("/usr/bin:/bin")},
	})
}

// The tagged tests install a report check for the final scan.
var checkScan func(testing.TB, *pb.RunResponse, int)

// Run with and without -tags frontseat_observation in the Linux dev container.
// Time the command, runner and removal of its logs, with inputs already staged.
func BenchmarkWorkerRecording(b *testing.B) {
	const files = 800
	for _, task := range []struct{ name, script string }{
		{"files", "sha256sum data* >/dev/null"},
		{"compile", "echo '#include <vector>\nint sum(std::vector<int> const& a){int n=0;for(auto x:a)n+=x;return n;}' | g++ -O2 -x c++ -c -o tmp/example.o -"},
	} {
		b.Run(task.name, func(b *testing.B) {
			w := newWorkerFixture(b)
			for i := range files {
				if err := os.WriteFile(filepath.Join(w.root, "data"+strconv.Itoa(i)), []byte("test"), 0600); err != nil {
					b.Fatal(err)
				}
			}
			var last *pb.RunResponse
			for b.Loop() {
				res, err := w.run(b.Context(), task.script)
				last = res
				if err != nil || res.ExitCode != 0 {
					b.Fatalf("run: %v, %v", res, err)
				}
				for _, name := range []string{"out", "err"} {
					if err := os.Remove(filepath.Join(w.base, name)); err != nil {
						b.Fatal(err)
					}
				}
			}
			if task.name == "files" && checkScan != nil {
				checkScan(b, last, files)
			}
		})
	}
}

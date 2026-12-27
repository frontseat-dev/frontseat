package lifecycle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestProgramIdentityUsesEveryBlockInOrder(t *testing.T) {
	const size = 1 << 20
	a, b := strings.Repeat("a", size), strings.Repeat("b", size)
	for _, data := range []string{"", "a", a, a + "b", a + b, b + a, strings.Repeat(a+b, 4) + "last"} {
		sum := sha256.New()
		io.WriteString(sum, "frontseat-program-sha256-1MiB\x00")
		for start := 0; start < len(data); start += size {
			part := data[start:min(start+size, len(data))]
			digest := sha256.Sum256([]byte(part))
			sum.Write(digest[:])
		}
		want := hex.EncodeToString(sum.Sum(nil))
		for _, r := range []io.Reader{strings.NewReader(data), iotest.HalfReader(strings.NewReader(data))} {
			if got, err := programID(r); err != nil || got != want {
				t.Fatalf("size %d got %s, %v, want %s", len(data), got, err, want)
			}
		}
	}
}

func TestProgramIdentityRejectsPartialReads(t *testing.T) {
	failure := errors.New("read failed")
	for _, err := range []error{failure, io.ErrUnexpectedEOF} {
		r := io.MultiReader(bytes.NewReader(make([]byte, (1<<20)+7)), iotest.ErrReader(err))
		if id, got := programID(r); !errors.Is(got, err) || id != "" {
			t.Fatalf("got %q, %v", id, got)
		}
	}
}

func TestProgramIdentityAgreesWithDaemonAndDetectsRewrite(t *testing.T) {
	file := told(t)
	program := programOf(file)
	if err := os.WriteFile(program, bytes.Repeat([]byte("a"), (2<<20)+1), 0600); err != nil {
		t.Fatal(err)
	}
	check := func() string {
		t.Helper()
		_, daemon := madeAt(t, time.Now(), file, nil)
		client, err := readOf(file, program, nil, nil)
		if err != nil || client.Made != daemon.Made {
			t.Fatal(client.Made, daemon.Made, err)
		}
		return client.Made.Program
	}
	before := check()
	again(t, program, func(data []byte) { data[1<<20] = 'b' })
	if check() == before {
		t.Fatal("same-size edit in second block was missed")
	}
}

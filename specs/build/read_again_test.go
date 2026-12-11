package build_test

import (
	"fmt"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// What an action read of a file it was given stays read when it opens
// the file again: a file of its root is the object its digest names,
// which cannot change while the action runs, so the worker lets the
// kernel keep what was read of it across opens. A tool that opens one
// file more than once, as the go command reads a source file's imports,
// then hashes it, then vet reads it, is served again what the kernel
// still holds, and opening it no longer drops that. The test asks the kernel which of a file's pages it holds
// (mincore). The control is a file of the same root the test never
// read, of which the kernel holds none: what the test reads of the kernel
// tells the two apart.
func TestWhatAnActionReadOfAFileItWasGivenStaysReadWhenItOpensItAgain(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	source := spec.changedSource()
	said := nonce(spec)
	// Each file holds what no other does, so that no other file of the
	// root is the same object, which the kernel would hold as one.
	source.says("lab", "fixtures/pages/read.txt", strings.Repeat("read "+said+"\n", 8192))
	source.says("lab", "fixtures/pages/unread.txt", strings.Repeat("unread "+said+"\n", 8192))
	source.says("lab", "fixtures/pages/pages.go", "package pages\n")
	source.says("lab", "fixtures/pages/pages_test.go", pagesTest)
	workspace := source.workspaceOf("fixtures")

	build := workspace.build(testsOnly()).succeeded()
	test := "//lab/fixtures:go.test/pages"
	spec.Expect(testsOf(build)).To(ContainElement(test), build.diagnostics())
	spec.Expect(build.cameFrom(test)).To(Equal("executed"))
	printed := build.printed(test)
	unread, unreadOf := heldOf(printed, "unread.txt: %d of %d pages held\n")
	read, readOf := heldOf(printed, "read.txt: %d of %d pages held after it was opened again")
	spec.Expect(unreadOf).To(BeNumerically(">", 1), printed)
	spec.Expect(unread).To(BeZero(), printed)
	spec.Expect(readOf).To(BeNumerically(">", 1), printed)
	spec.Expect(read).To(Equal(readOf), printed)
}

// heldOf is what the fixture's test printed of a file's pages, by the
// line's form: how many the kernel held, of how many; none of none
// where it printed no such line.
func heldOf(printed, form string) (int, int) {
	name := form[:strings.Index(form, ":")+1]
	for _, line := range strings.Split(printed, "\n") {
		at := strings.Index(line, name)
		if at < 0 || (at > 0 && line[at-1] != ' ' && line[at-1] != '\t') {
			continue
		}
		var n, of int
		if _, err := fmt.Sscanf(line[at:]+"\n", form, &n, &of); err == nil {
			return n, of
		}
	}
	return 0, 0
}

// pagesTest is the test of the fixture's package pages: what of each
// file the kernel holds, as mincore says of a mapping of it, before and
// after the file was read and opened again, as often as five times.
var pagesTest = fmt.Sprintf(`package pages

import (
	"fmt"
	"os"
	"syscall"
	"testing"
	"unsafe"
)

// held is how many of a file's pages the kernel holds, of how many the
// file has.
func held(t *testing.T, name string) (int, int) {
	t.Helper()
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	size := int(info.Size())
	mapped, err := syscall.Mmap(int(f.Fd()), 0, size, syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Munmap(mapped)
	page := os.Getpagesize()
	pages := make([]byte, (size+page-1)/page)
	if _, _, errno := syscall.Syscall(syscall.SYS_MINCORE, uintptr(unsafe.Pointer(&mapped[0])), uintptr(size), uintptr(unsafe.Pointer(&pages[0]))); errno != 0 {
		t.Fatal(errno)
	}
	n := 0
	for _, p := range pages {
		n += int(p & 1)
	}
	return n, len(pages)
}

func TestWhatWasReadStaysRead(t *testing.T) {
	n, of := held(t, "unread.txt")
	fmt.Printf("unread.txt: %%d of %%d pages held\n", n, of)
	// The kernel may let go of a page it holds whenever it needs the
	// memory, so a file read and opened again is looked at a few times
	// before it is said to be held only in part.
	for tries := 0; tries < 5; tries++ {
		if _, err := os.ReadFile("read.txt"); err != nil {
			t.Fatal(err)
		}
		if n, of = held(t, "read.txt"); n == of {
			break
		}
	}
	fmt.Printf("read.txt: %%d of %%d pages held after it was opened again\n", n, of)
}
`)

package release_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/release"
)

func TestARecordIsWrittenExactlyAndReadOnlyAsWritten(t *testing.T) {
	this, libs, platform := commit(1), strings.Repeat("ab", 20), commit(3)
	written := release.RecordOf("services", map[string]string{"services": this, "platform": platform, "libs": libs}).Text()
	want := "frontseat release record 1\n\nthis " + this + " services\nrepository " + libs + " libs\nrepository " + platform + " platform\n"
	if written != want {
		t.Fatalf("the record is written\n%s\nwant\n%s", written, want)
	}
	read, ok := release.ReadRecord(written, this)
	if !ok || read.Text() != written || read.This.Repository != "services" || len(read.Others) != 2 {
		t.Fatalf("the record written is read as %+v, %v", read, ok)
	}
	// A checkout a daemon was given has no name, and records no other.
	alone := release.RecordOf("", map[string]string{"": this}).Text()
	if alone != "frontseat release record 1\n\nthis "+this+"\n" {
		t.Errorf("a checkout's record is %q", alone)
	}
	if _, ok := release.ReadRecord(alone, this); !ok {
		t.Error("a checkout's record is not read")
	}
	for name, message := range map[string]string{
		"no message":                      "",
		"a person's message":              "the first release\n",
		"a later form":                    strings.Replace(written, "record 1", "record 2", 1),
		"another commit than the tag's":   strings.Replace(written, "this "+this, "this "+commit(9), 1),
		"no line feed at its end":         strings.TrimSuffix(written, "\n"),
		"a line after":                    written + "signed-off-by: someone\n",
		"an empty line after":             written + "\n",
		"a commit in capitals":            strings.Replace(written, libs, strings.ToUpper(libs), 1),
		"a commit cut short":              strings.Replace(written, libs, libs[:12], 1),
		"names out of order":              "frontseat release record 1\n\nthis " + this + " services\nrepository " + platform + " platform\nrepository " + libs + " libs\n",
		"a name twice":                    "frontseat release record 1\n\nthis " + this + " services\nrepository " + libs + " services\n",
		"two spaces":                      strings.Replace(written, "repository "+libs, "repository  "+libs, 1),
		"a checkout's record with others": "frontseat release record 1\n\nthis " + this + "\nrepository " + libs + " libs\n",
		"no line between":                 strings.Replace(written, "1\n\nthis", "1\nthis", 1),
		"a line feed and a return":        strings.ReplaceAll(written, "\n", "\r\n"),
		"larger than a record is":         "frontseat release record 1\n\nthis " + this + " " + strings.Repeat("x", 64<<10) + "\n",
		"a repository line first":         "frontseat release record 1\n\nrepository " + this + " services\n",
		"a this line among others":        written + "this " + this + " again\n",
		"a name that climbs":              "frontseat release record 1\n\nthis " + this + " ../../../.config/git\n",
		"a name that is a path":           "frontseat release record 1\n\nthis " + this + " /etc\n",
		"a name that is here":             "frontseat release record 1\n\nthis " + this + " .\n",
		"a name that is above":            "frontseat release record 1\n\nthis " + this + " ..\n",
		"another repository that climbs":  "frontseat release record 1\n\nthis " + this + " services\nrepository " + libs + " ../libs\n",
	} {
		if read, ok := release.ReadRecord(message, this); ok {
			t.Errorf("%s is read as a record: %s", name, fmt.Sprint(read))
		}
	}
}

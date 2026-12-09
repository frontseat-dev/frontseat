package reapi

import (
	"testing"
	"time"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
)

// A tree seen held is gone by for as long as an answer is (exec.Lasts),
// and no longer: past it, the grid is asked again. The control is a
// second short of it.
func TestATreeSeenHeldIsGoneByForAsLongAsAnAnswerIs(t *testing.T) {
	now := time.Now()
	g := &Grid{stored: stored{now: func() time.Time { return now }}}
	tree, root := digest.NewFromBlob([]byte("tree")), digest.NewFromBlob([]byte("root"))
	_, _, asked := g.storedRoot(tree)
	g.sawStored(tree, root, asked)

	now = now.Add(exec.Lasts - time.Second)
	if got, known, _ := g.storedRoot(tree); !known || got != root {
		t.Errorf("a second short of how long an answer lasts: root %v, known %v; want %v known", got, known, root)
	}
	now = now.Add(time.Second)
	if _, known, _ := g.storedRoot(tree); known {
		t.Error("as long as an answer lasts after it was seen: known; want the grid asked again")
	}
}

// A tree seen held while the grid was found to have let something go is
// not kept: it was asked of before that was known. The control is the
// same tree seen with nothing let go of meanwhile, which is kept.
func TestATreeSeenHeldAcrossALossIsNotKept(t *testing.T) {
	g := &Grid{}
	tree, root := digest.NewFromBlob([]byte("tree")), digest.NewFromBlob([]byte("root"))
	_, _, asked := g.storedRoot(tree)
	g.letGo()
	g.sawStored(tree, root, asked)
	if _, known, _ := g.storedRoot(tree); known {
		t.Error("seen held across a loss: known; want it not kept")
	}

	_, _, asked = g.storedRoot(tree)
	g.sawStored(tree, root, asked)
	if got, known, _ := g.storedRoot(tree); !known || got != root {
		t.Errorf("the control, nothing let go of meanwhile: root %v, known %v; want %v known", got, known, root)
	}
}

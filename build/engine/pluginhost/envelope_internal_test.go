package pluginhost

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A call is written to a module as the Call message that names its
// method and carries its request is, byte for byte: of a request that
// holds something, and of one that holds nothing, which the message
// leaves out.
func TestACallIsWrittenAsItsCallMessageIs(t *testing.T) {
	t.Parallel()
	for _, request := range []proto.Message{
		&pluginv1.AnalyzeRequest{Roots: []string{"app", "lib"}, Context: &pluginv1.Context{Root: "/root"}},
		&pluginv1.DescribeRequest{},
	} {
		in, err := proto.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		want, err := proto.Marshal(&pluginv1.Call{Method: "Analyze", Request: in})
		if err != nil {
			t.Fatal(err)
		}
		got, err := enveloped("Analyze", request)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%T was written %x (%v), want %x", request, got, err, want)
		}
	}
}

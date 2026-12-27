package reapi

import (
	"context"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/build/execution"
)

func archiveKey(integrity string) *repb.Digest {
	return digest.NewFromBlob([]byte("frontseat: verified npm archive " + integrity)).ToProto()
}

// LookupArchive only trusts the mapping from Frontseat's private storage.
// Third-party REAPI services need no client action-cache write access.
func (g *Grid) LookupArchive(ctx context.Context, integrity string) (execution.Digest, error) {
	var zero execution.Digest
	if g.local == nil {
		return zero, nil
	}
	result, err := once(ctx, g.client, "", archiveKey(integrity))
	if status.Code(err) == codes.NotFound {
		return zero, nil
	}
	if err != nil {
		return zero, err
	}
	files := result.GetOutputFiles()
	if len(files) != 1 || files[0].GetPath() != "archive" {
		return zero, nil
	}
	d := files[0].GetDigest()
	if ok, err := g.holds(ctx, []*repb.Digest{d}); err != nil || !ok {
		return zero, err
	}
	return execution.Digest{Hash: d.GetHash(), Size: d.GetSizeBytes()}, nil
}

// StoreArchive publishes the mapping only after the blob is in the CAS.
func (g *Grid) StoreArchive(ctx context.Context, integrity, file string, content execution.Digest) error {
	d := digest.Digest{Hash: content.Hash, Size: content.Size}
	if _, _, err := g.client.UploadIfMissing(ctx, uploadinfo.EntryFromFile(d, file)); err != nil {
		return err
	}
	if g.local == nil {
		return nil
	}
	result := &repb.ActionResult{OutputFiles: []*repb.OutputFile{{Path: "archive", Digest: d.ToProto()}}}
	_, err := g.client.UpdateActionResult(ctx, &repb.UpdateActionResultRequest{ActionDigest: archiveKey(integrity), ActionResult: result})
	return err
}

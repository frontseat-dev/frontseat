package reapi

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
)

func TestUploadsShareOnlyActiveDigests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var u uploads
		x, y, z := uploadinfo.EntryFromBlob([]byte("x")), uploadinfo.EntryFromBlob([]byte("y")), uploadinfo.EntryFromBlob([]byte("z"))
		release := make(chan struct{})
		batches := make(chan string, 10)
		send := func(ctx context.Context, entries ...*uploadinfo.Entry) ([]digest.Digest, int64, error) {
			var names string
			for _, e := range entries {
				names += string(e.Contents)
			}
			batches <- names
			if names == "xy" {
				<-release
			}
			return nil, int64(len(entries)), nil
		}
		start := func(ctx context.Context, scope string, entries ...*uploadinfo.Entry) <-chan error {
			done := make(chan error, 1)
			go func() { _, _, err := u.send(ctx, scope, send, entries...); done <- err }()
			synctest.Wait()
			return done
		}
		empty := uploadinfo.EntryFromBlob(nil)
		owner := start(t.Context(), "a", x, y, empty)
		select {
		case err := <-start(t.Context(), "a", empty, uploadinfo.EntryFromBlob([]byte("w"))):
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Error("an empty blob blocked an unrelated upload")
		}
		follower := start(t.Context(), "a", y, z)
		ctx, cancel := context.WithCancel(t.Context())
		waiter := start(ctx, "a", y)
		cancel()
		if err := <-waiter; !errors.Is(err, context.Canceled) {
			t.Errorf("waiter: %v", err)
		}
		if err := <-start(t.Context(), "b", y); err != nil {
			t.Fatal(err)
		}
		select {
		case <-follower:
			t.Fatal("returned before shared upload")
		default:
		}
		close(release)
		if err := <-owner; err != nil {
			t.Fatal(err)
		}
		if err := <-follower; err != nil {
			t.Fatal(err)
		}
		if err := <-start(t.Context(), "a", y); err != nil {
			t.Fatal(err)
		}
		close(batches)
		var got []string
		for b := range batches {
			got = append(got, b)
		}
		if !slices.Equal(got, []string{"xy", "w", "z", "y", "y"}) {
			t.Errorf("batches %v", got)
		}
	})
}

func TestUploadWaiterRetriesFromItsOwnFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var u uploads
		d := digest.NewFromBlob([]byte("abc"))
		first := uploadinfo.EntryFromFile(d, "old")
		second := uploadinfo.EntryFromFile(d, "new")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls []string
		send := func(ctx context.Context, entries ...*uploadinfo.Entry) ([]digest.Digest, int64, error) {
			calls = append(calls, entries[0].Path)
			if entries[0] == first {
				<-ctx.Done()
				return nil, 0, ctx.Err()
			}
			return []digest.Digest{d}, d.Size, nil
		}
		go func() {
			if _, _, err := u.send(ctx, "", send, first); !errors.Is(err, context.Canceled) {
				t.Errorf("owner: %v", err)
			}
		}()
		synctest.Wait()
		go func() {
			if _, n, err := u.send(t.Context(), "", send, second); err != nil || n != d.Size {
				t.Errorf("retry: %d %v", n, err)
			}
		}()
		synctest.Wait()
		if len(calls) != 1 {
			t.Error("did not wait for owner")
		}
		cancel()
		synctest.Wait()
		if !slices.Equal(calls, []string{"old", "new"}) {
			t.Error(calls)
		}
	})
}

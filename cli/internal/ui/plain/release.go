package plain

import (
	"fmt"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
	"github.com/frontseat-dev/frontseat/sdk/go/enum"
)

// Release writes what a release did: each unit and the tag it was given,
// and how the release ended: that its tags are pushed, or that they are
// still to be, and why.
func (p Printer) Release(release *buildv1.Release) {
	for _, unit := range release.GetUnits() {
		// A prerelease its unit does not tag was built, and no more.
		if len(unit.GetTags()) == 0 {
			fmt.Fprintf(p.Out, "%s  %s  built, not tagged\n", named(unit.GetEntity()), shown(unit.GetVersion()))
		}
		for _, tag := range unit.GetTags() {
			did := "tagged"
			if unit.GetAlreadyReleased() {
				did = "was tagged already"
			}
			fmt.Fprintf(p.Out, "%s  %s  %s %s in %s  (%.12s)\n", named(unit.GetEntity()), shown(unit.GetVersion()), did, shown(tag.GetName()), shown(tag.GetRepository()), shown(tag.GetCommit()))
		}
		// What it built to ship, each file by the Component it belongs
		// to and its name there, with the sha256 a checksum file would
		// hold of it.
		for _, artifact := range unit.GetArtifacts() {
			fmt.Fprintf(p.Out, "  %s  %s  %s  %d bytes\n", shown(artifact.GetDigest().GetHash()), named(artifact.GetEntity()), shown(artifact.GetName()), artifact.GetDigest().GetSizeBytes())
		}
		// What became of each publish of it, and why one failed.
		for _, published := range unit.GetPublishes() {
			if published.GetFailure() == "" {
				fmt.Fprintf(p.Out, "  published by %s\n", shown(published.GetLabel()))
				continue
			}
			fmt.Fprintf(p.Out, "  not published by %s: %s\n", shown(published.GetLabel()), shown(published.GetFailure()))
		}
	}
	state := enum.Word(release.GetState())
	tagged := false
	for _, unit := range release.GetUnits() {
		tagged = tagged || len(unit.GetTags()) > 0
	}
	switch release.GetState() {
	case buildv1.Release_STATE_UNPUSHED:
		// Why it is, where the release says: which tag was not sent.
		why := ""
		if release.GetFailure() != "" {
			why = ": " + shown(release.GetFailure())
		}
		fmt.Fprintf(p.Out, "%s  unpushed: its tags are in the workspace and are not pushed%s\n", shown(release.GetId()), why)
	case buildv1.Release_STATE_SUCCEEDED:
		if tagged {
			fmt.Fprintf(p.Out, "%s  %s: its tags are pushed\n", shown(release.GetId()), state)
			break
		}
		fmt.Fprintf(p.Out, "%s  %s\n", shown(release.GetId()), state)
	case buildv1.Release_STATE_FAILED:
		fmt.Fprintf(p.Out, "%s  FAILED: %s\n", shown(release.GetId()), shown(release.GetFailure()))
	default:
		fmt.Fprintf(p.Out, "%s  %s\n", shown(release.GetId()), state)
	}
}

// named is an entity as a line names it (entity.Ref.Short).
func named(ref *typev1.EntityRef) string { return shown(entity.FromProto(ref).Short()) }

// Began writes that a release has begun, by its id, so that whoever is
// interrupted can find it again.
func (p Printer) Began(release string) {
	fmt.Fprintf(p.Out, "releasing %s\n", shown(release))
}

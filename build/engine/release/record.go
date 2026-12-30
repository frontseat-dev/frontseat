package release

import "github.com/frontseat-dev/frontseat/common/vcs"

// Committed identifies one repository at a release.
type Committed = vcs.Committed

// Record is shared by release planning and workspace checkout.
type Record = vcs.Record

// ReadRecord verifies the tag message against the commit it names.
func ReadRecord(message, tagged string) (Record, bool) {
	return vcs.ReadRecord(message, tagged)
}

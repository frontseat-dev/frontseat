// Package image is the local stack's one image, beside what it is built
// of (Dockerfile, rootfs): the files of it a program carries in itself,
// since it runs where the repository may not be. What they say is read
// by stack/local.
package image

import (
	_ "embed"
)

// Runner is the file that names the image actions run in, as the stack's
// image holds it (rootfs/etc/frontseat/runner-image).
//
//go:embed rootfs/etc/frontseat/runner-image
var Runner []byte

// Slots is the file that says how many actions the grid's worker runs at
// once, each a worker to the scheduler (rootfs/etc/frontseat/slots), and
// Services the one that says how many tests with services it runs
// beside them (rootfs/etc/frontseat/services), each a worker too.
//
//go:embed rootfs/etc/frontseat/slots
var Slots []byte

//go:embed rootfs/etc/frontseat/services
var Services []byte

// Egress is the file that says how many of the slots reach the network
// (rootfs/etc/frontseat/egress): each runs an action as Buildbarn runs
// one, and each other slot at the grid's one root, recording what the
// action touches (bb/worker.jsonnet).
//
//go:embed rootfs/etc/frontseat/egress
var Egress []byte

// Changes is the file that says how many of the slots that reach no
// network let an action write the files of its root and keep what it
// changed of it (rootfs/etc/frontseat/changes), each advertising it
// (changes=v1) beside what it records (bb/worker.jsonnet): the slots
// right before those that reach the network.
//
//go:embed rootfs/etc/frontseat/changes
var Changes []byte

package service

// What a workspace's daemon keeps of what it evaluated, and how many graph
// requests it lets hold source at once (owner, 2026-11-15). Each is a
// measured starting point, and changed only with a measurement beside it.
// What is kept is held by TestAThousandModulesAreKeptWithinWhatADaemonKeeps;
// how many are admitted, by TestQueuedGraphRequestsOwnAsManySourcesAsAreAdmitted
// for the session and by the daemon's own tests, which make their sessions
// with these.
const (
	// retainedRecords and retainedWireBytes bound what a session keeps
	// between requests beside its evaluation: plugin answers, repository
	// configuration and the queries of its trace, and the bytes of the
	// answers. A request that goes over them still returns its whole
	// result; the session then lets go of the answers neither its
	// evaluation nor a plan kept of it rests on, and never of those, so a
	// workspace that does not fit is kept whole all the same, and
	// evaluated and planned once. Letting go of the evaluation there had a
	// workspace of 97 evaluations, whose answers are 34.7 MB, planned again
	// for every request, 35 s a build in which nothing changed (2026-12-19).
	// A workspace of 1,000 Go modules that are
	// each a Component keeps 6,701 records and 1,612,500 bytes of one profile
	// (TestAThousandModulesAreKeptWithinWhatADaemonKeeps). The records were
	// 8,192 until that was measured: a workspace of some 1,220 such modules
	// would have gone over, so they are 32,768 (owner, 2026-11-15), which
	// holds some 4,900 at that ratio, of one profile; no workspace of that
	// size has been measured. They say when answers nothing rests on are
	// let go of, and bound neither the answers a workspace rests on nor
	// the daemon's memory: graphs, source and plugins are not counted.
	//
	// The bytes were 8 MiB until the Go plugin compiled what a module is
	// built with of its workspace apart: with those two actions more for
	// each module that requires another, the thousand modules keep some
	// 9.1 MiB (9,104,600 bytes measured), and at 8 MiB were evaluated for
	// every build, as what went over a limit then was. They are 12 MiB
	// (owner, 2026-12-09). A text that answers share, a script every
	// module's action holds, is counted once since the session keeps it
	// once (keptWire): the thousand modules keep 3,766,858 bytes of
	// 11,696,000 before (2026-12-12).
	retainedRecords   = 32768
	retainedWireBytes = 12 << 20
	// graphRequestsAdmitted graph requests own source at once, each from
	// taking it through the projection it returns; the rest wait, holding
	// none, and are not capped in number. Each one admitted costs one
	// source of the workspace while the rest wait
	// (TestQueuedGraphRequestsOwnAsManySourcesAsAreAdmitted). A build
	// takes the snapshot it began with and waits for none of them to take
	// source; the evaluation itself is for one request at a time, builds
	// and graph queries alike.
	graphRequestsAdmitted = 2
)

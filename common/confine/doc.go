// Package confine is how a worker starts an action and confines it: the
// program a runner starts around every action's command,
// frontseat-confine, and what the daemon tells it. It is the one
// implementation of that, for the daemon that writes an action's file
// (exec/tools), for the runner that starts it (grid/runner) and for the
// program on the worker (cmd/frontseat-confine).
//
// The daemon sends an action's own command, as its plugin wrote it, and
// says what the confiner is told of it in a file of its input root
// (ActionFile, Action): data, never a script. The runner starts the
// confiner it holds, of its own build, around every command (Command):
// told the root as the runner found it, the way up to it from where the
// command runs, the request's environment as data, and then the
// command, and started with no environment of its own, so that nothing
// a client or a worker puts in a request reaches what confines the
// action. No request names the confiner, nor can skip it. It finds the
// root, makes the action's home and temporary directory in it, and its
// TMPDIR beside it on the runner's filesystem, whose files keep their
// modes as the worker's mount does not, sets the action's environment,
// confines it and runs the command as its child. A root that holds no
// action's file is an action of another client's (Bazel's): it is
// confined all the same, with the environment its request gives, a
// temporary directory of its own and no root it is held to.
//
// An action is confined by the sandbox it runs in: one of the grid's
// runner sandboxes, an OpenShell sandbox that runs one action at a time,
// holds the action's build directory and no other's, and reaches the
// network only where it is one of those an action that fetches is sent
// to (stage's network property). Within it, the program confines the
// action by Landlock before running it (confineTo), since one sandbox
// runs one action after another: an action writes its own root, the
// output files beside it, its temporaries and the devices that keep
// nothing. With --private-shm it can also create regular files on a
// noexec tmpfs at /dev/shm. The launcher must give each runner an
// exclusive mount. The runner checks its flags and initial contents,
// then empties it before and after each action. Mount flags alone
// cannot prove exclusivity. Never enable this on a shared mount.
// OpenShell refuses a sandbox made in one of its own;
// Landlock makes none. The program stays the command's parent, a
// subreaper, and kills whatever the command left running once it ends
// (supervise), so that nothing of one action runs into the next.
//
// # What is in an action's key
//
// What is confined: the action's file, in its input root's digest, and
// what its runner gives it, said by one platform property, the digest
// of a measured record (common/runner/given). Nothing of which program
// confines: no path, no digest of this source, no format. A change here
// that the record's probe does not see changes no key, and what the grid
// kept before it is answered after it; a change it sees changes the
// record, whose test fails until it is measured anew, which changes
// every key. A file that names what this program does not read is
// refused by name (exit 127), so a daemon that writes more than a
// worker's confiner reads fails loudly, never silently. What it runs is
// the worker's, outside it: /bin/sh is of the worker's image, which the
// action's platform names.
package confine

// Command frontseat-confine is what a worker's runner starts around every
// action's command: it makes the action's home in its root and runs the
// command with its environment, confined, in the runner sandbox that
// holds it. All it does is common/confine's (Run). It is built
// statically, so that nothing a dynamic loader reads of its environment
// runs in it, and installed beside the runner, at /bb/frontseat-confine.
package main

import "github.com/frontseat-dev/frontseat/common/confine"

func main() { confine.Run() }

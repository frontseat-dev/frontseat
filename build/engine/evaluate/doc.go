// Package evaluate is one evaluation: for one source, from its files to a
// plan. The source of a run is a snapshot: the repositories as they were
// when the run began, which everything the run does reads. What a plugin
// answered is kept by the daemon, in Answers, and given again for as
// long as what the plugin read is the same. A daemon's Session keeps an
// evaluation too, and the plan last asked of it, and holds them to the
// source by what was read. Builds, runs and graph requests take their
// own copies from that session. A run selects its program from the whole
// plan on the same snapshot it uses for execution. Evaluation folds
// project requirements and action reads into entity dependencies.
package evaluate

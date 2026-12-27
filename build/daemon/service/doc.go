// Package service serves the build and graph APIs and owns durable run records.
// Evaluation and execution live behind its private engine and execution packages;
// workspace service behavior belongs to the workspace feature.
package service

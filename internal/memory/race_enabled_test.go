//go:build race

package memory

// raceEnabled reports a race-detector build, whose instrumentation slows a
// timed test by an order of magnitude, so an absolute wall-clock bound is
// checked only without it.
const raceEnabled = true

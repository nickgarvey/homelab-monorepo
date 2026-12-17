//go:build race

package reader

// The race detector multiplies allocations, so memory assertions are skipped.
const raceEnabled = true

package domain

// Stage1Output is a stored legacy stage-1 output read during idempotent v2
// migration so un-consolidated memories are bridged into global/cards/.
type Stage1Output struct {
	ThreadID        string
	SourceUpdatedAt int64
	RawMemory       string
	Summary         string
	Slug            string
	GeneratedAt     int64
}

// Readiness reports whether the owner's memory knowledge base has a valid
// summary and enough learned sources/cards for readiness checks.
type Readiness struct {
	Ready          bool
	MaxThreadCount int
	ValidSummary   bool
}

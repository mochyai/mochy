package data

// SetSweepLimitsForTest overrides the per-pass Sweep scan and delete caps for
// tests and returns a restore function.
func SetSweepLimitsForTest(maxScan, maxDeletes int) func() {
	oldScan, oldDel := sweepMaxScan, sweepMaxDeletes
	sweepMaxScan, sweepMaxDeletes = maxScan, maxDeletes
	return func() {
		sweepMaxScan, sweepMaxDeletes = oldScan, oldDel
	}
}

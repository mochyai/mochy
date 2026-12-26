package app

import "time"

var t0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

var testPolicy = ReclaimPolicy{
	SignTTL: 10 * time.Minute, SignGetTTL: time.Hour, ReadDeadline: 5 * time.Minute,
	UploadGrace: 2 * time.Minute, ReadGrace: time.Hour,
}

func SetAvatarBackfillBatchForTest(b *AvatarBackfiller, n int) { b.batch = n }

package jobs

import "time"

// ErrSavepointLost exposes errSavepointLost to the external tests.
var ErrSavepointLost = errSavepointLost

// RequeueDelay exposes requeueDelay, and MaxRequeueDelay its cap, to the
// external tests (backlog 2.164).
func RequeueDelay(attempt int) time.Duration { return requeueDelay(attempt) }

const MaxRequeueDelay = maxRequeueDelay

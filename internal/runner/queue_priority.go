package runner

import (
	"fmt"
	"time"
)

// A continuation attempt (attempt_number > 1) belongs to a task cycle that is
// already in flight, so finishing it before starting unrelated work avoids the
// convoy effect. That intent is a bounded advantage, not an unbounded priority
// class.
//
// Treating every retry as strictly older than every fresh attempt let one task's
// revision loop hold the head of the queue for its whole duration: a queued
// first attempt waited 9.9 hours while retries of another task kept being
// ordered ahead of it. The advantage is now a fixed discount on the retry's
// queue time, so a short cycle still wins while a long loop eventually yields to
// work that has been waiting longer.
const ContinuationPriorityBonus = 15 * time.Minute

// QueueOrderTime is the instant a queued attempt competes on. A continuation
// subtracts the bonus, which is what makes it win a short race without ever
// overtaking a task that has already waited longer than the bonus.
func QueueOrderTime(createdAt time.Time, attemptNumber int) time.Time {
	if attemptNumber > 1 {
		return createdAt.Add(-ContinuationPriorityBonus)
	}
	return createdAt
}

// continuationPriorityIntervalSQL exposes the same bound to the claim query so
// the SQL and in-memory schedulers cannot drift apart.
func continuationPriorityIntervalSQL() string {
	return fmt.Sprintf("%d minutes", int(ContinuationPriorityBonus.Minutes()))
}

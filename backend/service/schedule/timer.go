package schedule

import (
	"log"
	"time"
)

// Changes coalesce: SQLite, not the channel, owns the next deadline.
func (s *Service) wakeScheduler() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) run() {
	defer close(s.done)
	for s.ctx.Err() == nil {
		next, err := s.repo.NextScheduleAt()
		switch {
		case err != nil:
			log.Printf("读取下次调度时间: %v", err)
			s.waitUntil(time.Now().Add(time.Second))
		case next == 0:
			select {
			case <-s.ctx.Done():
			case <-s.wake:
			}
		case s.waitUntil(time.Unix(next, 0)):
			if s.dispatch(time.Now()) {
				// Avoid spinning on a failed claim or a full worker pool.
				// Freeing a slot or changing a task interrupts the backoff.
				s.waitUntil(time.Now().Add(time.Second))
			}
		}
	}

	// Let any in-flight manual claim finish adding its job before Wait.
	s.mu.Lock()
	s.mu.Unlock()
	s.jobs.Wait()
}

// A Go timer measures elapsed time, whereas Cron follows wall time. Recheck
// long waits after clock adjustments or resume without polling SQLite.
func (s *Service) waitUntil(deadline time.Time) bool {
	for s.ctx.Err() == nil {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return true
		}
		timer := time.NewTimer(min(remaining, time.Minute))
		select {
		case <-s.ctx.Done():
			timer.Stop()
			return false
		case <-s.wake:
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
	return false
}

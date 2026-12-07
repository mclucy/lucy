package install

import (
	"context"
	"sync"
)

// runPool performs up to count indexed jobs on at most workers goroutines. A
// job that reports stop ends the run after in-flight jobs finish. The earliest
// failing index decides the error, and complete reports whether every job ran
// without stopping.
func runPool(
	ctx context.Context,
	count, workers int,
	job func(int) (stop bool, err error),
) (complete bool, resultErr error) {
	if count == 0 {
		return ctx.Err() == nil, ctx.Err()
	}
	workers = min(max(workers, 1), count)
	var (
		mu        sync.Mutex
		next      int
		stoppedAt = count
		errs      = make([]error, count)
		group     sync.WaitGroup
	)
	for range workers {
		group.Go(func() {
			for {
				mu.Lock()
				if stoppedAt != count || next >= count || ctx.Err() != nil {
					mu.Unlock()
					return
				}
				index := next
				next++
				mu.Unlock()
				stop, err := job(index)
				if !stop && err == nil {
					continue
				}
				mu.Lock()
				if index < stoppedAt {
					stoppedAt = index
				}
				errs[index] = err
				mu.Unlock()
				return
			}
		})
	}
	group.Wait()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	for _, err := range errs {
		if err != nil {
			return false, err
		}
	}
	return stoppedAt == count, nil
}

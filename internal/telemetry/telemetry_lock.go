package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

var errLockBusy = errors.New("telemetry: state is busy")

type fileLock struct {
	file *os.File
}

func (lock *fileLock) release() {
	unlockFile(lock.file)
	_ = lock.file.Close()
}

// enterOperation serializes one state mutation inside the process and, when
// supported, across processes. wait semantics: zero tries once, a positive
// duration is one budget shared by both layers, and a negative duration waits
// until ctx ends.
func (c *Client) enterOperation(ctx context.Context, wait time.Duration) (func(), error) {
	return c.enterLocked(ctx, wait, c.sem, c.lockPath())
}

// enterUpload serializes upload runs without holding the state lock across
// network calls. It shares the wait semantics of enterOperation.
func (c *Client) enterUpload(ctx context.Context, wait time.Duration) (func(), error) {
	return c.enterLocked(ctx, wait, c.uploadSem, c.uploadLockPath())
}

// enterLocked claims the in-process slot and the file lock under one wait
// budget. Lock order is always the caller's slot first, then the file lock.
func (c *Client) enterLocked(ctx context.Context, wait time.Duration, slot chan struct{}, path string) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var deadline time.Time
	if wait > 0 {
		deadline = time.Now().Add(wait)
	}
	if err := acquireProcessSlot(ctx, slot, wait, deadline); err != nil {
		return nil, err
	}
	lock, err := c.lockFile(ctx, path, remainingWait(wait, deadline))
	if err != nil {
		<-slot
		return nil, err
	}
	return func() {
		lock.release()
		<-slot
	}, nil
}

// acquireProcessSlot claims an in-process slot under the same wait budget as
// the file lock.
func acquireProcessSlot(ctx context.Context, slot chan struct{}, wait time.Duration, deadline time.Time) error {
	if wait == 0 {
		select {
		case slot <- struct{}{}:
			return nil
		default:
			return errLockBusy
		}
	}
	var expired <-chan time.Time
	if wait > 0 {
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case slot <- struct{}{}:
		return nil
	case <-expired:
		return errLockBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

// remainingWait reports how much of the wait budget is left for the next lock
// layer. Zero means the budget is spent, so that layer tries once.
func remainingWait(wait time.Duration, deadline time.Time) time.Duration {
	if wait <= 0 {
		return wait
	}
	return max(time.Until(deadline), 0)
}

func (c *Client) lockFile(ctx context.Context, path string, wait time.Duration) (*fileLock, error) {
	if err := c.ensureDirectories(); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("telemetry: open lock: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("telemetry: secure lock: %w", err)
	}
	var deadline time.Time
	if wait > 0 {
		deadline = time.Now().Add(wait)
	}
	for {
		locked, lockErr := tryFileLock(file)
		if lockErr != nil {
			_ = file.Close()
			return nil, fmt.Errorf("telemetry: lock state: %w", lockErr)
		}
		if locked {
			return &fileLock{file: file}, nil
		}
		if wait == 0 {
			_ = file.Close()
			return nil, errLockBusy
		}
		if wait > 0 && !time.Now().Before(deadline) {
			_ = file.Close()
			return nil, errLockBusy
		}
		poll := 20 * time.Millisecond
		if wait > 0 {
			poll = min(poll, max(time.Until(deadline), 0))
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = file.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

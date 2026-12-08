package telemetry

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type preparedRecord struct {
	entry queueEntry
}

type preparedBatch struct {
	records []preparedRecord
	body    []byte
}

// Flush performs one bounded upload run. Network, health, and protocol failures
// appear in FlushResult; errors are limited to local state I/O.
func (c *Client) Flush(ctx context.Context) (FlushResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result := FlushResult{}
	if c.disabled {
		result.Skipped = true
		result.Reason = SkipDisabled
		return result, nil
	}
	if environmentDisabled() {
		result.Skipped = true
		result.Reason = SkipEnvironment
		return result, nil
	}
	if c.endpoint == "" {
		result.Skipped = true
		result.Reason = SkipEndpoint
		return result, nil
	}
	releaseUpload, err := c.enterUpload(ctx, 0)
	if err != nil {
		if errors.Is(err, errLockBusy) {
			result.Skipped = true
			result.Reason = SkipBusy
			return result, nil
		}
		return result, err
	}
	defer releaseUpload()

	flushContext, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	now := c.now()
	skipped := make(map[string]struct{})

	batch, remaining, skip, err := c.prepareUpload(flushContext, skipped, now)
	if err != nil {
		return result, err
	}
	result.Remaining = remaining
	if skip != nil {
		result.Skipped = true
		result.Reason = skip.reason
		result.Detail = skip.detail
		return result, nil
	}
	if flushContext.Err() != nil {
		return result, nil
	}
	if err := c.checkHealth(flushContext); err != nil {
		if errors.Is(flushContext.Err(), context.Canceled) {
			return result, nil
		}
		detail, remaining, stateErr := c.deferUploadRetry("health check: "+sanitizeErrorText(err), now)
		if stateErr != nil {
			return result, stateErr
		}
		result.Skipped = true
		result.Reason = SkipCooldown
		result.Detail = detail
		result.Remaining = remaining
		return result, nil
	}

	for range maxBatches {
		if flushContext.Err() != nil {
			break
		}
		if len(batch.records) == 0 {
			batch, remaining, skip, err = c.prepareUpload(flushContext, skipped, now)
			if err != nil {
				return result, err
			}
			result.Remaining = remaining
			if skip != nil || len(batch.records) == 0 {
				break
			}
		}
		accepted, rejected, delta, uploadErr := c.uploadRecords(flushContext, batch.body)
		result.Attempted += len(batch.records)
		outcome, applyErr := c.applyUploadOutcome(flushContext, batch, accepted, rejected, delta, uploadErr, skipped, now)
		if applyErr != nil {
			return result, applyErr
		}
		result.Accepted += len(outcome.accepted)
		result.Rejected += len(outcome.rejected)
		result.Remaining = outcome.remaining
		if outcome.stop {
			result.Detail = outcome.detail
			return result, nil
		}
		batch = preparedBatch{}
	}
	if result.Attempted == 0 && result.Remaining == 0 {
		result.Skipped = true
		result.Reason = SkipEmpty
	}
	return result, nil
}

type uploadSkip struct {
	reason SkipReason
	detail string
}

type uploadOutcome struct {
	accepted  []queueEntry
	rejected  []queueEntry
	remaining int
	stop      bool
	detail    string
}

// prepareUpload runs one short state transaction: it prunes, checks policy and
// cooldown, and prepares the next batch body. The upload lock is already held,
// so no other uploader can drain the queue while the batch is in flight.
func (c *Client) prepareUpload(
	ctx context.Context,
	skipped map[string]struct{},
	now time.Time,
) (preparedBatch, int, *uploadSkip, error) {
	release, err := c.enterOperation(ctx, lockWait)
	if err != nil {
		return preparedBatch{}, 0, nil, err
	}
	defer release()
	state, _, err := c.loadState(c.now())
	if err != nil {
		return preparedBatch{}, 0, nil, err
	}
	if enabled, _, reason := c.effective(state); !enabled {
		return preparedBatch{}, len(state.Queue), &uploadSkip{reason: reason}, nil
	}
	removed := c.pruneQueue(state, now)
	if len(state.Queue) == 0 {
		if err := c.persistQueueChange(state, now, removed, nil); err != nil {
			return preparedBatch{}, 0, nil, err
		}
		return preparedBatch{}, 0, &uploadSkip{reason: SkipEmpty}, nil
	}
	if !state.CooldownUntil.IsZero() && now.Before(state.CooldownUntil) {
		if err := c.persistQueueChange(state, now, removed, nil); err != nil {
			return preparedBatch{}, 0, nil, err
		}
		return preparedBatch{}, len(state.Queue), &uploadSkip{
			reason: SkipCooldown,
			detail: "retry after " + state.CooldownUntil.UTC().Format(time.RFC3339),
		}, nil
	}
	batch, missing := c.prepareBatch(state, skipped)
	if len(missing) > 0 {
		c.dropEntries(state, missing)
	}
	if err := c.persistQueueChange(state, now, removed, missing); err != nil {
		return preparedBatch{}, 0, nil, err
	}
	c.pruneQueueOrphans(state)
	return batch, len(state.Queue), nil, nil
}

// persistQueueChange saves the state when records left the queue and deletes
// their payload files afterwards.
func (c *Client) persistQueueChange(state *persistedState, now time.Time, removed, missing []queueEntry) error {
	if len(removed) == 0 && len(missing) == 0 {
		return nil
	}
	if err := c.saveState(state, now); err != nil {
		return err
	}
	c.deleteQueuePayloads(removed)
	c.deleteQueuePayloads(missing)
	return nil
}

// applyUploadOutcome merges one upload's result into freshly loaded state. The
// state lock is held only for this local transaction, never for the request.
// The transaction uses its own bounded context because the flush deadline may
// already be exhausted when the last request fails; the outcome still has to
// be persisted. The original context remains the source of failure
// classification.
func (c *Client) applyUploadOutcome(
	ctx context.Context,
	batch preparedBatch,
	acceptedIDs []string,
	rejectedIDs []wireRejection,
	delta TransportStats,
	uploadErr error,
	skipped map[string]struct{},
	now time.Time,
) (uploadOutcome, error) {
	outcomeCtx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	release, err := c.enterOperation(outcomeCtx, lockWait)
	if err != nil {
		return uploadOutcome{}, err
	}
	defer release()
	state, _, err := c.loadState(c.now())
	if err != nil {
		return uploadOutcome{}, err
	}
	delta.applyTo(state)
	if uploadErr != nil {
		if failure, isHTTP := errors.AsType[*httpError](uploadErr); isHTTP && failure.batchInvalid {
			rejected := c.applyRejectedBatch(state, batch.records)
			state.LastError = sanitizeErrorText(uploadErr)
			state.CooldownUntil = time.Time{}
			if err := c.saveState(state, now); err != nil {
				return uploadOutcome{}, err
			}
			c.deleteQueuePayloads(rejected)
			return uploadOutcome{rejected: rejected, remaining: len(state.Queue)}, nil
		}
		message := sanitizeErrorText(uploadErr)
		if errors.Is(ctx.Err(), context.Canceled) {
			state.LastError = message
		} else {
			state.deferRetry(now, cooldown, message)
		}
		if err := c.saveState(state, now); err != nil {
			return uploadOutcome{}, err
		}
		return uploadOutcome{remaining: len(state.Queue), stop: true, detail: state.LastError}, nil
	}
	accepted, rejected := c.applyUploadResult(state, batch.records, acceptedIDs, rejectedIDs, skipped, now)
	state.LastError = ""
	state.CooldownUntil = time.Time{}
	if err := c.saveState(state, now); err != nil {
		return uploadOutcome{}, err
	}
	c.deleteQueuePayloads(accepted)
	c.deleteQueuePayloads(rejected)
	classified := len(accepted) + len(rejected)
	switch {
	case classified == 0:
		return uploadOutcome{
			accepted: accepted, rejected: rejected, remaining: len(state.Queue),
			stop: true, detail: "server did not acknowledge any record in the batch",
		}, nil
	case classified < len(batch.records):
		return uploadOutcome{
			accepted: accepted, rejected: rejected, remaining: len(state.Queue),
			stop:   true,
			detail: fmt.Sprintf("server classified %d of %d records in the batch", classified, len(batch.records)),
		}, nil
	}
	return uploadOutcome{accepted: accepted, rejected: rejected, remaining: len(state.Queue)}, nil
}

func (c *Client) deferUploadRetry(message string, now time.Time) (string, int, error) {
	retryCtx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	release, err := c.enterOperation(retryCtx, lockWait)
	if err != nil {
		return "", 0, err
	}
	defer release()
	state, _, err := c.loadState(c.now())
	if err != nil {
		return "", 0, err
	}
	state.deferRetry(now, cooldown, message)
	if err := c.saveState(state, now); err != nil {
		return "", 0, err
	}
	return state.LastError, len(state.Queue), nil
}

// prepareBatch loads the oldest records that fit both server bounds. Records
// whose outbox files are missing or corrupt are returned for local dropping so
// they cannot block healthy records.
func (c *Client) prepareBatch(state *persistedState, skipped map[string]struct{}) (preparedBatch, []queueEntry) {
	batch := preparedBatch{
		records: make([]preparedRecord, 0, min(len(state.Queue), maxRecordsPerRequest)),
	}
	missing := make([]queueEntry, 0)
	batch.body = append(batch.body, `{"records":[`...)
	for _, entry := range state.Queue {
		if _, skip := skipped[entry.ID]; skip {
			continue
		}
		if len(batch.records) >= maxRecordsPerRequest {
			break
		}
		record, err := c.readQueueRecord(entry.ID)
		if err != nil {
			c.debug("telemetry: dropping unreadable outbox record", "id", entry.ID, "error", err)
			missing = append(missing, entry)
			continue
		}
		encoded, err := marshalCanonical(wireRecord{ID: entry.ID, Type: entry.Type, Payload: record.Payload})
		if err != nil || len(encoded) > maxRecordBytes {
			missing = append(missing, entry)
			continue
		}
		separator := 0
		if len(batch.records) > 0 {
			separator = 1
		}
		if len(batch.records) > 0 && len(batch.body)+separator+len(encoded)+len(`]}`) > maxRequestBytes {
			break
		}
		if separator == 1 {
			batch.body = append(batch.body, ',')
		}
		batch.body = append(batch.body, encoded...)
		batch.records = append(batch.records, preparedRecord{entry: entry})
	}
	batch.body = append(batch.body, `]}`...)
	return batch, missing
}

func (c *Client) dropEntries(state *persistedState, entries []queueEntry) {
	if len(entries) == 0 {
		return
	}
	c.removeEntries(state, entries)
	state.countDropped(entries)
}

func (c *Client) applyUploadResult(
	state *persistedState,
	prepared []preparedRecord,
	acceptedIDs []string,
	rejectedIDs []wireRejection,
	skipped map[string]struct{},
	now time.Time,
) ([]queueEntry, []queueEntry) {
	acceptedSet := make(map[string]struct{}, len(acceptedIDs))
	for _, id := range acceptedIDs {
		acceptedSet[id] = struct{}{}
	}
	rejectedSet := make(map[string]struct{}, len(rejectedIDs))
	for _, rejection := range rejectedIDs {
		rejectedSet[rejection.ID] = struct{}{}
	}
	accepted := make([]queueEntry, 0)
	rejected := make([]queueEntry, 0)
	removed := make(map[string]struct{})
	for _, item := range prepared {
		if _, ok := acceptedSet[item.entry.ID]; ok {
			delete(rejectedSet, item.entry.ID)
			if _, duplicate := removed[item.entry.ID]; duplicate {
				continue
			}
			removed[item.entry.ID] = struct{}{}
			accepted = append(accepted, item.entry)
			if state.rememberAccepted(item.entry.ID) {
				switch item.entry.Type {
				case recordTypeEvent:
					state.Accepted.Events++
					state.Accepted.EventPayloadBytes += item.entry.PayloadBytes
				case recordTypeReport:
					state.Accepted.Reports++
					state.Accepted.ReportBodyBytes += item.entry.BodyBytes
				}
				state.Accepted.Records++
			}
			continue
		}
		if _, ok := rejectedSet[item.entry.ID]; ok {
			removed[item.entry.ID] = struct{}{}
			rejected = append(rejected, item.entry)
			state.countRejected(item.entry.PayloadBytes)
			continue
		}
		skipped[item.entry.ID] = struct{}{}
	}
	c.removeEntries(state, append(accepted, rejected...))
	return accepted, rejected
}

func (c *Client) applyRejectedBatch(state *persistedState, prepared []preparedRecord) []queueEntry {
	entries := make([]queueEntry, 0, len(prepared))
	for _, item := range prepared {
		entries = append(entries, item.entry)
		state.countRejected(item.entry.PayloadBytes)
	}
	c.removeEntries(state, entries)
	return entries
}

// removeEntries drops the named queue entries and keeps QueueBytes exact.
func (c *Client) removeEntries(state *persistedState, entries []queueEntry) {
	if len(entries) == 0 {
		return
	}
	remove := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		remove[entry.ID] = struct{}{}
	}
	kept := state.Queue[:0]
	var queueBytes int64
	for _, entry := range state.Queue {
		if _, drop := remove[entry.ID]; drop {
			continue
		}
		kept = append(kept, entry)
		queueBytes += entry.PayloadBytes
	}
	state.Queue = kept
	state.QueueBytes = queueBytes
}

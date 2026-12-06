package telemetry

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type preparedRecord struct {
	entry        queueEntry
	payloadBytes int64
	encoded      []byte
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
		if ignoreLockBusy(err) {
			result.Skipped = true
			result.Reason = SkipBusy
			return result, nil
		}
		return result, err
	}
	defer releaseUpload()

	flushContext, cancel := context.WithTimeout(ctx, c.limits.FlushTimeout)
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
		detail, remaining, stateErr := c.deferUploadRetry(
			"health check: "+sanitizeErrorText(err),
			now,
		)
		if stateErr != nil {
			return result, stateErr
		}
		result.Skipped = true
		result.Reason = SkipCooldown
		result.Detail = detail
		result.Remaining = remaining
		return result, nil
	}

	for range c.limits.MaxBatches {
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
		upload, delta, uploadErr := c.uploadRecords(flushContext, batch.body)
		result.Attempted += len(batch.records)
		accepted, rejected, remaining, stop, detail, applyErr := c.applyUploadOutcome(
			flushContext,
			batch,
			upload,
			delta,
			uploadErr,
			skipped,
			now,
		)
		if applyErr != nil {
			return result, applyErr
		}
		result.Accepted += len(accepted)
		result.Rejected += len(rejected)
		result.AcceptedIDs = append(result.AcceptedIDs, entryIDs(accepted)...)
		result.RejectedIDs = append(result.RejectedIDs, entryIDs(rejected)...)
		result.Remaining = remaining
		if stop {
			result.Detail = detail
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

// prepareUpload runs one short state transaction: it prunes, checks policy and
// cooldown, and prepares the next batch body. The upload lock is already held,
// so no other uploader can drain the queue while the batch is in flight.
func (c *Client) prepareUpload(ctx context.Context, skipped map[string]struct{}, now time.Time) (preparedBatch, int, *uploadSkip, error) {
	release, err := c.enterOperation(ctx, c.limits.LockWait)
	if err != nil {
		return preparedBatch{}, 0, nil, err
	}
	defer release()
	state, _, err := c.loadState(c.now())
	if err != nil {
		return preparedBatch{}, 0, nil, err
	}
	enabled, _, reason := c.effective(state)
	if !enabled {
		return preparedBatch{}, len(state.Queue), &uploadSkip{reason: reason}, nil
	}
	removed := c.pruneQueue(state, now)
	if len(state.Queue) == 0 {
		if len(removed) > 0 {
			if err := c.saveState(state, now); err != nil {
				return preparedBatch{}, 0, nil, err
			}
		}
		c.deleteQueuePayloads(removed)
		return preparedBatch{}, 0, &uploadSkip{reason: SkipEmpty}, nil
	}
	if !state.CooldownUntil.IsZero() && now.Before(state.CooldownUntil) {
		if len(removed) > 0 {
			if err := c.saveState(state, now); err != nil {
				return preparedBatch{}, 0, nil, err
			}
		}
		c.deleteQueuePayloads(removed)
		return preparedBatch{}, len(state.Queue), &uploadSkip{
			reason: SkipCooldown,
			detail: "retry after " + state.CooldownUntil.UTC().Format(time.RFC3339),
		}, nil
	}
	batch, missing := c.prepareBatch(state, skipped)
	if len(missing) > 0 {
		c.dropEntries(state, missing)
	}
	if len(removed) > 0 || len(missing) > 0 {
		if err := c.saveState(state, now); err != nil {
			return preparedBatch{}, 0, nil, err
		}
	}
	c.deleteQueuePayloads(removed)
	c.deleteQueuePayloads(missing)
	c.pruneQueueOrphans(state)
	return batch, len(state.Queue), nil, nil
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
	upload uploadResult,
	delta transportDelta,
	uploadErr error,
	skipped map[string]struct{},
	now time.Time,
) (accepted []queueEntry, rejected []queueEntry, remaining int, stop bool, detail string, err error) {
	outcomeCtx, cancel := context.WithTimeout(context.Background(), c.limits.LockWait)
	defer cancel()
	release, err := c.enterOperation(outcomeCtx, c.limits.LockWait)
	if err != nil {
		return nil, nil, 0, false, "", err
	}
	defer release()
	state, _, err := c.loadState(c.now())
	if err != nil {
		return nil, nil, 0, false, "", err
	}
	delta.applyTo(state)
	if uploadErr != nil {
		if failure, isHTTP := errors.AsType[*httpError](uploadErr); isHTTP && failure.batchInvalid {
			rejected = c.applyRejectedBatch(state, batch.records)
			state.LastError = sanitizeErrorText(uploadErr)
			state.CooldownUntil = time.Time{}
			if err := c.saveState(state, now); err != nil {
				return nil, nil, 0, false, "", err
			}
			c.deleteQueuePayloads(rejected)
			return nil, rejected, len(state.Queue), false, "", nil
		}
		message := sanitizeErrorText(uploadErr)
		if errors.Is(ctx.Err(), context.Canceled) {
			state.LastError = message
		} else {
			state.deferRetry(now, c.limits.Cooldown, message)
		}
		if err := c.saveState(state, now); err != nil {
			return nil, nil, 0, false, "", err
		}
		return nil, nil, len(state.Queue), true, state.LastError, nil
	}
	accepted, rejected = c.applyUploadResult(state, batch.records, upload, skipped, now)
	state.LastError = ""
	state.CooldownUntil = time.Time{}
	if err := c.saveState(state, now); err != nil {
		return nil, nil, 0, false, "", err
	}
	c.deleteQueuePayloads(accepted)
	c.deleteQueuePayloads(rejected)
	classified := len(accepted) + len(rejected)
	if classified == 0 {
		return accepted, rejected, len(state.Queue), true, "server did not acknowledge any record in the batch", nil
	}
	if classified < len(batch.records) {
		return accepted, rejected, len(state.Queue), true, fmt.Sprintf("server classified %d of %d records in the batch", classified, len(batch.records)), nil
	}
	return accepted, rejected, len(state.Queue), false, "", nil
}

func (c *Client) deferUploadRetry(message string, now time.Time) (string, int, error) {
	retryCtx, cancel := context.WithTimeout(context.Background(), c.limits.LockWait)
	defer cancel()
	release, err := c.enterOperation(retryCtx, c.limits.LockWait)
	if err != nil {
		return "", 0, err
	}
	defer release()
	state, _, err := c.loadState(c.now())
	if err != nil {
		return "", 0, err
	}
	state.deferRetry(now, c.limits.Cooldown, message)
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
		records: make([]preparedRecord, 0, min(len(state.Queue), c.limits.MaxRecordsPerRequest)),
	}
	missing := make([]queueEntry, 0)
	estimated := len(`{"records":[]}`)
	for _, entry := range state.Queue {
		if _, skip := skipped[entry.ID]; skip {
			continue
		}
		if len(batch.records) >= c.limits.MaxRecordsPerRequest {
			break
		}
		record, err := c.readQueueRecord(entry.ID)
		if err != nil {
			c.debug("telemetry: dropping unreadable outbox record", "id", entry.ID, "error", err)
			missing = append(missing, entry)
			continue
		}
		encoded, err := marshalCanonical(wireRecord{ID: entry.ID, Type: entry.Type, Payload: record.Payload})
		if err != nil || len(encoded) > c.limits.MaxRecordBytes {
			missing = append(missing, entry)
			continue
		}
		additional := len(encoded)
		if len(batch.records) > 0 {
			additional++
		}
		if len(batch.records) > 0 && estimated+additional > c.limits.MaxRequestBytes {
			break
		}
		estimated += additional
		batch.records = append(batch.records, preparedRecord{
			entry:        entry,
			payloadBytes: int64(len(record.Payload)),
			encoded:      encoded,
		})
	}
	batch.body = make([]byte, 0, estimated)
	batch.body = append(batch.body, `{"records":[`...)
	for index := range batch.records {
		if index > 0 {
			batch.body = append(batch.body, ',')
		}
		batch.body = append(batch.body, batch.records[index].encoded...)
		batch.records[index].encoded = nil
	}
	batch.body = append(batch.body, `]}`...)
	return batch, missing
}

func (c *Client) dropEntries(state *persistedState, entries []queueEntry) {
	if len(entries) == 0 {
		return
	}
	drop := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		drop[entry.ID] = struct{}{}
	}
	c.removeQueueIDs(state, drop)
	state.countDropped(entries)
}

func (c *Client) applyUploadResult(state *persistedState, prepared []preparedRecord, upload uploadResult, skipped map[string]struct{}, now time.Time) ([]queueEntry, []queueEntry) {
	acceptedIDs := make(map[string]struct{}, len(upload.accepted))
	for _, id := range upload.accepted {
		acceptedIDs[id] = struct{}{}
	}
	rejectedIDs := make(map[string]struct{}, len(upload.rejected))
	for _, rejection := range upload.rejected {
		rejectedIDs[rejection.ID] = struct{}{}
	}
	accepted := make([]queueEntry, 0)
	rejected := make([]queueEntry, 0)
	remove := make(map[string]struct{})
	for _, item := range prepared {
		if _, ok := acceptedIDs[item.entry.ID]; ok {
			delete(rejectedIDs, item.entry.ID)
			if _, duplicate := remove[item.entry.ID]; duplicate {
				continue
			}
			remove[item.entry.ID] = struct{}{}
			accepted = append(accepted, item.entry)
			if !state.rememberAccepted(item.entry.ID) {
				continue
			}
			switch item.entry.Type {
			case recordTypeEvent:
				state.Accepted.Events++
				state.Accepted.EventPayloadBytes += item.payloadBytes
			case recordTypeReport:
				state.Accepted.Reports++
				state.Accepted.ReportBodyBytes += item.entry.BodyBytes
			}
			continue
		}
		if _, ok := rejectedIDs[item.entry.ID]; ok {
			remove[item.entry.ID] = struct{}{}
			rejected = append(rejected, item.entry)
			state.countRejected(item.payloadBytes)
			continue
		}
		skipped[item.entry.ID] = struct{}{}
	}
	c.removeQueueIDs(state, remove)
	state.LastUploadAt = now.UTC()
	return accepted, rejected
}

func (c *Client) applyRejectedBatch(state *persistedState, prepared []preparedRecord) []queueEntry {
	remove := make(map[string]struct{}, len(prepared))
	rejected := make([]queueEntry, 0, len(prepared))
	for _, item := range prepared {
		remove[item.entry.ID] = struct{}{}
		rejected = append(rejected, item.entry)
		state.countRejected(item.payloadBytes)
	}
	c.removeQueueIDs(state, remove)
	return rejected
}

func (c *Client) removeQueueIDs(state *persistedState, remove map[string]struct{}) {
	if len(remove) == 0 {
		return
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

func entryIDs(entries []queueEntry) []string {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	return ids
}

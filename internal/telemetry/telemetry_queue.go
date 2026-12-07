package telemetry

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type recordType string

const (
	recordTypeEvent  recordType = payloadTypeEvent
	recordTypeReport recordType = payloadTypeReport
)

// queuedRecord is one durable outbox entry. The payload is stored verbatim so
// retries send identical bytes with the same record ID.
type queuedRecord struct {
	SchemaVersion int            `json:"schema_version"`
	ID            string         `json:"id"`
	Type          recordType     `json:"type"`
	CreatedAt     time.Time      `json:"created_at"`
	BodyBytes     int64          `json:"body_bytes,omitempty"`
	Payload       jsontext.Value `json:"payload"`
}

type payloadResult struct {
	Payload   any
	BodyBytes int64
	Truncated bool
}

type payloadBuilder func(state *persistedState, id string, now time.Time) (payloadResult, error)

func (c *Client) enqueue(ctx context.Context, kind recordType, build payloadBuilder) (Submission, error) {
	if c.disabled {
		return Submission{Reason: SkipDisabled}, nil
	}
	release, err := c.enterOperation(ctx, enqueueLockWait)
	if err != nil {
		if errors.Is(err, errLockBusy) {
			return Submission{Reason: SkipBusy}, nil
		}
		return Submission{}, err
	}
	defer release()

	now := c.now()
	state, _, err := c.loadState(now)
	if err != nil {
		return Submission{}, err
	}
	if enabled, _, reason := c.effective(state); !enabled {
		return Submission{Reason: reason}, nil
	}
	state.ensureIdentity(now)
	id := NewUUID()
	built, err := build(state, id, now)
	if err != nil {
		return Submission{}, err
	}
	data, err := marshalCanonical(built.Payload)
	if err != nil {
		return Submission{}, fmt.Errorf("telemetry: encode record: %w", err)
	}
	built.Truncated, err = c.fitRecord(kind, id, &built, &data)
	if err != nil {
		return Submission{}, err
	}
	record := queuedRecord{
		SchemaVersion: SchemaVersion,
		ID:            id,
		Type:          kind,
		CreatedAt:     now.UTC(),
		BodyBytes:     built.BodyBytes,
		Payload:       jsontext.Value(data),
	}
	if err := c.writeQueueRecord(record); err != nil {
		return Submission{}, err
	}
	state.Queue = append(state.Queue, queueEntry{
		ID:           id,
		Type:         kind,
		Sequence:     state.NextSequence,
		CreatedAt:    now.UTC(),
		PayloadBytes: int64(len(data)),
		BodyBytes:    built.BodyBytes,
	})
	state.NextSequence++
	removed := c.pruneQueue(state, now)
	if err := c.saveState(state, now); err != nil {
		_ = os.Remove(c.queueRecordPath(id))
		return Submission{}, err
	}
	c.deleteQueuePayloads(removed)
	c.pruneQueueOrphans(state)
	return Submission{
		Queued:        true,
		RecordID:      id,
		Truncated:     built.Truncated,
		QueuedRecords: len(state.Queue),
	}, nil
}

// fitRecord trims a report body until the complete serialized wire record fits
// the per-record bound, and rejects an event that does not fit. Event payloads
// are already bounded strictly enough that they must fit without adjustment.
func (c *Client) fitRecord(kind recordType, id string, built *payloadResult, data *[]byte) (bool, error) {
	encoded, err := marshalRecord(id, kind, *data)
	if err != nil {
		return false, err
	}
	if len(encoded) <= maxRecordBytes {
		return built.Truncated, nil
	}
	if kind == recordTypeEvent {
		return false, fmt.Errorf(
			"%w: serialized record is %d bytes, limit %d",
			ErrInvalidEvent,
			len(encoded),
			maxRecordBytes,
		)
	}
	report, trimmed, err := c.trimReportToRecord(id, built.Payload.(reportPayload))
	if err != nil {
		return false, err
	}
	*data = trimmed
	built.BodyBytes = int64(len(report.Body))
	return true, nil
}

// trimReportToRecord keeps the longest body prefix whose serialized record
// fits the per-record bound. Serialized size never shrinks as the body grows,
// which turns the search into a bisection over body length.
func (c *Client) trimReportToRecord(id string, report reportPayload) (reportPayload, []byte, error) {
	empty := report
	empty.Body = ""
	trimmedData, err := marshalCanonical(empty)
	if err != nil {
		return reportPayload{}, nil, fmt.Errorf("telemetry: encode report: %w", err)
	}
	encoded, err := marshalRecord(id, recordTypeReport, trimmedData)
	if err != nil {
		return reportPayload{}, nil, err
	}
	if len(encoded) > maxRecordBytes {
		return reportPayload{}, nil, fmt.Errorf("%w: record metadata exceeds %d bytes", ErrInvalidReport, maxRecordBytes)
	}
	var best reportPayload
	var bestData []byte
	for low, high := 1, len(report.Body); low <= high; {
		middle := low + (high-low)/2
		candidate := report
		candidate.Body = truncateUTF8(report.Body, middle)
		data, err := marshalCanonical(candidate)
		if err != nil {
			return reportPayload{}, nil, fmt.Errorf("telemetry: encode report: %w", err)
		}
		encoded, err := marshalRecord(id, recordTypeReport, data)
		if err != nil {
			return reportPayload{}, nil, err
		}
		if len(encoded) <= maxRecordBytes {
			best, bestData = candidate, data
			low = middle + 1
		} else {
			high = middle - 1
		}
	}
	if len(best.Body) == 0 {
		return reportPayload{}, nil, fmt.Errorf("%w: record metadata leaves no room for a body", ErrInvalidReport)
	}
	return best, bestData, nil
}

// marshalRecord encodes the wire envelope around an already encoded payload.
func marshalRecord(id string, kind recordType, data []byte) ([]byte, error) {
	encoded, err := marshalCanonical(wireRecord{ID: id, Type: kind, Payload: jsontext.Value(data)})
	if err != nil {
		return nil, fmt.Errorf("telemetry: encode record envelope: %w", err)
	}
	return encoded, nil
}

func (c *Client) writeQueueRecord(record queuedRecord) error {
	data, err := marshalCanonical(record)
	if err != nil {
		return fmt.Errorf("telemetry: encode outbox record: %w", err)
	}
	if err := writeFileAtomic(c.queueRecordPath(record.ID), data); err != nil {
		return fmt.Errorf("telemetry: write outbox record: %w", err)
	}
	return nil
}

func (c *Client) readQueueRecord(id string) (queuedRecord, error) {
	data, err := os.ReadFile(c.queueRecordPath(id))
	if err != nil {
		return queuedRecord{}, err
	}
	var record queuedRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return queuedRecord{}, fmt.Errorf("decode outbox record %s: %w", id, err)
	}
	if record.ID != id || len(record.Payload) == 0 ||
		(record.Type != recordTypeEvent && record.Type != recordTypeReport) {
		return queuedRecord{}, fmt.Errorf("outbox record %s is inconsistent", id)
	}
	return record, nil
}

func (c *Client) deleteQueuePayloads(entries []queueEntry) {
	for _, entry := range entries {
		if err := os.Remove(c.queueRecordPath(entry.ID)); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.debug("telemetry: remove outbox record failed", "id", entry.ID, "error", err)
		}
	}
}

// pruneQueue removes stale records first, then oldest records until both queue
// bounds hold. The record just enqueued is the newest and survives.
func (c *Client) pruneQueue(state *persistedState, now time.Time) []queueEntry {
	cutoff := now.Add(-maxRecordAge)
	removed := make([]queueEntry, 0)
	kept := state.Queue[:0]
	var totalBytes int64
	for _, entry := range state.Queue {
		if entry.CreatedAt.Before(cutoff) {
			removed = append(removed, entry)
			continue
		}
		kept = append(kept, entry)
		totalBytes += entry.PayloadBytes
	}
	state.Queue = kept
	for len(state.Queue) > 0 && (len(state.Queue) > maxQueuedRecords || totalBytes > maxQueuedBytes) {
		entry := state.Queue[0]
		state.Queue = state.Queue[1:]
		totalBytes -= entry.PayloadBytes
		removed = append(removed, entry)
	}
	state.QueueBytes = totalBytes
	state.countDropped(removed)
	return removed
}

func (c *Client) pruneQueueOrphans(state *persistedState) {
	entries, err := os.ReadDir(c.queueDirectory())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			c.debug("telemetry: read outbox directory failed", "error", err)
		}
		return
	}
	known := make(map[string]struct{}, len(state.Queue))
	for _, entry := range state.Queue {
		known[entry.ID] = struct{}{}
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		path := filepath.Join(c.queueDirectory(), name)
		if strings.HasPrefix(name, ".") {
			_ = os.Remove(path)
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		if _, exists := known[strings.TrimSuffix(name, ".json")]; !exists {
			_ = os.Remove(path)
		}
	}
}

func queueStatistics(state *persistedState) QueueStats {
	stats := QueueStats{
		Records:      len(state.Queue),
		PayloadBytes: state.QueueBytes,
	}
	for _, entry := range state.Queue {
		switch entry.Type {
		case recordTypeEvent:
			stats.Events++
		case recordTypeReport:
			stats.Reports++
			stats.ReportBodyBytes += entry.BodyBytes
		}
		if stats.Oldest.IsZero() || entry.CreatedAt.Before(stats.Oldest) {
			stats.Oldest = entry.CreatedAt
		}
	}
	return stats
}

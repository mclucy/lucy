package telemetry

import (
	"fmt"
	"time"
)

const maxEventDuration = 7 * 24 * time.Hour

type eventPayload struct {
	InvocationID   string  `json:"invocation_id"`
	InstallationID string  `json:"installation_id"`
	OccurredAt     string  `json:"occurred_at"`
	Operation      string  `json:"operation"`
	LucyVersion    string  `json:"lucy_version"`
	LucyCommit     string  `json:"lucy_commit"`
	Channel        string  `json:"channel"`
	OS             string  `json:"os"`
	Arch           string  `json:"arch"`
	DurationMS     *int64  `json:"duration_ms,omitempty"`
	Outcome        Outcome `json:"outcome"`
	ErrorCode      string  `json:"error_code"`
	SchemaVersion  int     `json:"schema_version"`
}

type reportPayload struct {
	ReportID       string `json:"report_id"`
	InstallationID string `json:"installation_id"`
	InvocationID   string `json:"invocation_id,omitempty"`
	Kind           string `json:"kind"`
	Agent          string `json:"agent,omitempty"`
	Model          string `json:"model,omitempty"`
	CreatedAt      string `json:"created_at"`
	SchemaVersion  int    `json:"schema_version"`
	Body           string `json:"body"`
}

type preparedEvent struct {
	invocationID     string
	operation        string
	durationMS       int64
	durationMeasured bool
	outcome          Outcome
	errorCode        string
	occurredAt       time.Time
}

type preparedReport struct {
	kind         ReportKind
	invocationID string
	agent        string
	model        string
	body         string
	createdAt    time.Time
}

func (c *Client) prepareEvent(event Event, now time.Time) (preparedEvent, error) {
	invocationID, err := normalizeUUID(event.InvocationID)
	if err != nil {
		return preparedEvent{}, fmt.Errorf("%w: invocation id: %v", ErrInvalidEvent, err)
	}
	operation, err := normalizeCommand(event.Operation)
	if err != nil {
		return preparedEvent{}, fmt.Errorf("%w: operation must be a command path without arguments", ErrInvalidEvent)
	}
	if event.Duration < 0 || event.Duration > maxEventDuration {
		return preparedEvent{}, fmt.Errorf("%w: duration out of range", ErrInvalidEvent)
	}
	switch event.Outcome {
	case OutcomeSuccess, OutcomeFailure, OutcomeCanceled:
	default:
		return preparedEvent{}, fmt.Errorf("%w: unknown outcome %q", ErrInvalidEvent, event.Outcome)
	}
	if event.ErrorCode != "" && !validCode(event.ErrorCode, 64) {
		return preparedEvent{}, fmt.Errorf("%w: invalid error code", ErrInvalidEvent)
	}
	occurredAt := event.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = now
	}
	durationMeasured := event.DurationMeasured || event.Duration > 0
	return preparedEvent{
		invocationID:     invocationID,
		operation:        operation,
		durationMS:       event.Duration.Milliseconds(),
		durationMeasured: durationMeasured,
		outcome:          event.Outcome,
		errorCode:        event.ErrorCode,
		occurredAt:       occurredAt.UTC(),
	}, nil
}

func (c *Client) buildEventPayload(event preparedEvent, state *persistedState) eventPayload {
	var durationMS *int64
	if event.durationMeasured {
		measured := event.durationMS
		durationMS = &measured
	}
	return eventPayload{
		InvocationID:   event.invocationID,
		InstallationID: state.InstallationID,
		OccurredAt:     event.occurredAt.Format(time.RFC3339),
		Operation:      event.operation,
		LucyVersion:    c.version,
		LucyCommit:     c.commit,
		Channel:        c.channel,
		OS:             c.os,
		Arch:           c.arch,
		DurationMS:     durationMS,
		Outcome:        event.outcome,
		ErrorCode:      event.errorCode,
		SchemaVersion:  SchemaVersion,
	}
}

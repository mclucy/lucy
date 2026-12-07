package telemetry

import (
	"fmt"
	"runtime"
	"time"
)

const maxEventDuration = 7 * 24 * time.Hour

// wireOutcome is the outcome token of an event payload.
type wireOutcome string

const (
	wireSuccess  wireOutcome = "success"
	wireFailure  wireOutcome = "failure"
	wireCanceled wireOutcome = "canceled"
)

type eventPayload struct {
	InvocationID   string      `json:"invocation_id"`
	InstallationID string      `json:"installation_id"`
	OccurredAt     string      `json:"occurred_at"`
	Operation      string      `json:"operation"`
	LucyVersion    string      `json:"lucy_version"`
	LucyCommit     string      `json:"lucy_commit"`
	Channel        string      `json:"channel"`
	OS             string      `json:"os"`
	Arch           string      `json:"arch"`
	DurationMS     *int64      `json:"duration_ms,omitempty"`
	Outcome        wireOutcome `json:"outcome"`
	ErrorCode      string      `json:"error_code"`
	SchemaVersion  int         `json:"schema_version"`
}

func buildEventPayload(client *Client, event Event, state *persistedState, now time.Time) (payloadResult, error) {
	invocationID, err := normalizeUUID(event.InvocationID)
	if err != nil {
		return payloadResult{}, fmt.Errorf("%w: invocation id: %v", ErrInvalidEvent, err)
	}
	operation, err := normalizeCommand(event.Operation)
	if err != nil {
		return payloadResult{}, fmt.Errorf("%w: operation must be a command path without arguments", ErrInvalidEvent)
	}
	outcome, err := outcomeValue(event.Outcome)
	if err != nil {
		return payloadResult{}, err
	}
	if err := validateOutcome(outcome); err != nil {
		return payloadResult{}, err
	}
	occurredAt := event.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = now
	}
	payload := eventPayload{
		InvocationID:   invocationID,
		InstallationID: state.InstallationID,
		OccurredAt:     occurredAt.UTC().Format(time.RFC3339),
		Operation:      operation,
		LucyVersion:    client.version,
		LucyCommit:     client.commit,
		Channel:        client.channel,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		SchemaVersion:  SchemaVersion,
	}
	switch value := outcome.(type) {
	case Success:
		payload.Outcome = wireSuccess
		duration := value.Duration.Milliseconds()
		payload.DurationMS = &duration
	case Failure:
		payload.Outcome = wireFailure
		payload.ErrorCode = value.Code
	case Canceled:
		payload.Outcome = wireCanceled
		payload.ErrorCode = string(value.Reason)
	}
	return payloadResult{Payload: payload}, nil
}

func validateOutcome(outcome Outcome) error {
	if outcome == nil {
		return fmt.Errorf("%w: missing outcome", ErrInvalidEvent)
	}
	switch value := outcome.(type) {
	case Success:
		if value.Duration < 0 || value.Duration > maxEventDuration {
			return fmt.Errorf("%w: duration out of range", ErrInvalidEvent)
		}
	case Failure:
		if !validToken(value.Code, 64, "-_.:") {
			return fmt.Errorf("%w: invalid error code", ErrInvalidEvent)
		}
		switch value.Kind {
		case FailureReported, FailurePanic, FailureUnreported:
		default:
			return fmt.Errorf("%w: unknown failure kind", ErrInvalidEvent)
		}
	case Canceled:
		if !value.Reason.valid() {
			return fmt.Errorf("%w: unknown cancel reason", ErrInvalidEvent)
		}
	default:
		return fmt.Errorf("%w: unsupported outcome %T", ErrInvalidEvent, outcome)
	}
	return nil
}

// outcomeValue normalizes a non-nil outcome pointer to the value its payload
// encodes, so validation and encoding read the same evidence. A typed nil is
// not an outcome.
func outcomeValue(outcome Outcome) (Outcome, error) {
	switch value := outcome.(type) {
	case nil:
		return nil, fmt.Errorf("%w: missing outcome", ErrInvalidEvent)
	case *Success:
		if value == nil {
			return nil, fmt.Errorf("%w: missing outcome", ErrInvalidEvent)
		}
		return *value, nil
	case *Failure:
		if value == nil {
			return nil, fmt.Errorf("%w: missing outcome", ErrInvalidEvent)
		}
		return *value, nil
	case *Canceled:
		if value == nil {
			return nil, fmt.Errorf("%w: missing outcome", ErrInvalidEvent)
		}
		return *value, nil
	}
	return outcome, nil
}

func (reason CancelReason) valid() bool {
	switch reason {
	case CancelRequested, CancelDeadline, CancelPromptAborted:
		return true
	}
	return false
}

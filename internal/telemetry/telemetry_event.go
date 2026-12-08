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

type reportPayload struct {
	ReportID       string   `json:"report_id"`
	InstallationID string   `json:"installation_id"`
	InvocationID   string   `json:"invocation_id,omitempty"`
	Kind           string   `json:"kind"`
	Agent          string   `json:"agent,omitempty"`
	Model          string   `json:"model,omitempty"`
	Stack          []string `json:"stack,omitempty"`
	CreatedAt      string   `json:"created_at"`
	SchemaVersion  int      `json:"schema_version"`
	Body           string   `json:"body"`
}

type preparedEvent struct {
	invocationID string
	operation    string
	outcome      Outcome
	occurredAt   time.Time
}

type preparedReport struct {
	kind         reportWireKind
	invocationID string
	agent        string
	model        string
	stack        []string
	body         string
	createdAt    time.Time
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
		if !validCode(value.Code, 64) {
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

func (c *Client) prepareEvent(event Event, now time.Time) (preparedEvent, error) {
	invocationID, err := normalizeUUID(event.InvocationID)
	if err != nil {
		return preparedEvent{}, fmt.Errorf("%w: invocation id: %v", ErrInvalidEvent, err)
	}
	operation, err := normalizeCommand(event.Operation)
	if err != nil {
		return preparedEvent{}, fmt.Errorf("%w: operation must be a command path without arguments", ErrInvalidEvent)
	}
	if err := validateOutcome(event.Outcome); err != nil {
		return preparedEvent{}, err
	}
	outcome, err := outcomeValue(event.Outcome)
	if err != nil {
		return preparedEvent{}, err
	}
	occurredAt := event.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = now
	}
	return preparedEvent{
		invocationID: invocationID,
		operation:    operation,
		outcome:      outcome,
		occurredAt:   occurredAt.UTC(),
	}, nil
}

func (c *Client) buildEventPayload(event preparedEvent, state *persistedState) eventPayload {
	payload := eventPayload{
		InvocationID:   event.invocationID,
		InstallationID: state.InstallationID,
		OccurredAt:     event.occurredAt.Format(time.RFC3339),
		Operation:      event.operation,
		LucyVersion:    c.version,
		LucyCommit:     c.commit,
		Channel:        c.channel,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		SchemaVersion:  SchemaVersion,
	}
	switch value := event.outcome.(type) {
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
	return payload
}

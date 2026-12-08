package telemetry

import (
	"fmt"
	"strings"
	"time"
)

// reportWireKind is the report kind token of a report payload.
type reportWireKind string

const (
	reportKindFailure  reportWireKind = "failure"
	reportKindPanic    reportWireKind = "panic"
	reportKindFeedback reportWireKind = "agent_feedback"
)

const (
	maxReportStack      = 32
	maxStackFrameBytes  = 160
	maxReportIdentifier = 64
)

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

func buildReportPayload(report Report, state *persistedState, id string, now time.Time) (payloadResult, error) {
	if report == nil {
		return payloadResult{}, fmt.Errorf("%w: missing report", ErrInvalidReport)
	}
	payload := reportPayload{
		ReportID:       id,
		InstallationID: state.InstallationID,
		SchemaVersion:  SchemaVersion,
	}
	createdAt := now
	switch value := report.(type) {
	case FailureReport:
		payload.Kind = string(reportKindFailure)
		payload.InvocationID = value.InvocationID
		payload.Body = value.Body
		createdAt = value.CreatedAt
	case PanicReport:
		payload.Kind = string(reportKindPanic)
		payload.InvocationID = value.InvocationID
		payload.Body = value.Body
		payload.Stack = sanitizeStack(value.Stack)
		createdAt = value.CreatedAt
	case AgentFeedback:
		payload.Kind = string(reportKindFeedback)
		payload.InvocationID = value.InvocationID
		payload.Agent = sanitizeReportIdentifier(value.Agent)
		payload.Model = sanitizeReportIdentifier(value.Model)
		payload.Body = value.Body
		createdAt = value.CreatedAt
	}
	if strings.TrimSpace(payload.InvocationID) != "" {
		invocationID, err := normalizeUUID(payload.InvocationID)
		if err != nil {
			return payloadResult{}, fmt.Errorf("%w: invocation id: %v", ErrInvalidReport, err)
		}
		payload.InvocationID = invocationID
	} else {
		payload.InvocationID = ""
	}
	body, truncated := sanitizeReportText(payload.Body, maxReportBodyBytes)
	if body == "" {
		return payloadResult{}, fmt.Errorf("%w: body is empty after sanitization", ErrInvalidReport)
	}
	payload.Body = body
	if !createdAt.IsZero() {
		payload.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	} else {
		payload.CreatedAt = now.UTC().Format(time.RFC3339)
	}
	return payloadResult{
		Payload:   payload,
		BodyBytes: int64(len(body)),
		Truncated: truncated,
	}, nil
}

func sanitizeReportIdentifier(raw string) string {
	return sanitizeIdentifier(raw, "._-/:@", maxReportIdentifier)
}

func sanitizeStack(raw []string) []string {
	if len(raw) > maxReportStack {
		raw = raw[:maxReportStack]
	}
	frames := make([]string, 0, len(raw))
	for _, frame := range raw {
		if cleaned := sanitizeIdentifier(frame, "._-/:@()*", maxStackFrameBytes); cleaned != "" {
			frames = append(frames, cleaned)
		}
	}
	return frames
}

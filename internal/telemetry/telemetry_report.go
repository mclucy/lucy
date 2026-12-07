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

func (c *Client) prepareReport(report Report, now time.Time) (preparedReport, bool, error) {
	if report == nil {
		return preparedReport{}, false, fmt.Errorf("%w: missing report", ErrInvalidReport)
	}
	prepared := preparedReport{}
	switch value := report.(type) {
	case FailureReport:
		prepared.kind = reportKindFailure
		prepared.invocationID = value.InvocationID
		prepared.body = value.Body
		prepared.createdAt = value.CreatedAt
	case PanicReport:
		prepared.kind = reportKindPanic
		prepared.invocationID = value.InvocationID
		prepared.body = value.Body
		prepared.stack = sanitizeStack(value.Stack)
		prepared.createdAt = value.CreatedAt
	case AgentFeedback:
		prepared.kind = reportKindFeedback
		prepared.invocationID = value.InvocationID
		prepared.agent = sanitizeReportIdentifier(value.Agent)
		prepared.model = sanitizeReportIdentifier(value.Model)
		prepared.body = value.Body
		prepared.createdAt = value.CreatedAt
	}
	if strings.TrimSpace(prepared.invocationID) != "" {
		invocationID, err := normalizeUUID(prepared.invocationID)
		if err != nil {
			return preparedReport{}, false, fmt.Errorf("%w: invocation id: %v", ErrInvalidReport, err)
		}
		prepared.invocationID = invocationID
	} else {
		prepared.invocationID = ""
	}
	body, truncated := sanitizeReportText(prepared.body, maxReportBodyBytes)
	if body == "" {
		return preparedReport{}, false, fmt.Errorf("%w: body is empty after sanitization", ErrInvalidReport)
	}
	prepared.body = body
	if prepared.createdAt.IsZero() {
		prepared.createdAt = now
	}
	prepared.createdAt = prepared.createdAt.UTC()
	return prepared, truncated, nil
}

func sanitizeReportIdentifier(raw string) string {
	return sanitizeIdentifier(raw, "._-/:@", maxReportIdentifier)
}

func sanitizeStack(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	if len(raw) > maxReportStack {
		raw = raw[:maxReportStack]
	}
	frames := make([]string, 0, len(raw))
	for _, frame := range raw {
		cleaned := sanitizeIdentifier(frame, "._-/:@()*", maxStackFrameBytes)
		if cleaned != "" {
			frames = append(frames, cleaned)
		}
	}
	return frames
}

func sanitizeIdentifier(raw, allowed string, maxBytes int) string {
	var builder strings.Builder
	for _, character := range strings.TrimSpace(raw) {
		switch {
		case character >= 'a' && character <= 'z':
		case character >= 'A' && character <= 'Z':
		case character >= '0' && character <= '9':
		case strings.ContainsRune(allowed, character):
		default:
			continue
		}
		builder.WriteRune(character)
		if builder.Len() >= maxBytes {
			break
		}
	}
	return builder.String()
}

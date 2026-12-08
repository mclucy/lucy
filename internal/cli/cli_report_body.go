package cli

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"
)

// ReportProjection selects the bounded text safe for telemetry transport.
// It omits the CLI's title, details, hint, and local log path.
type ReportProjection struct {
	Command string `json:"command"`
	Message string `json:"message,omitempty"`
}

func EncodeFailure(failure Failure, projection ReportProjection) string {
	fields := failure.fields()
	payload := struct {
		ReportProjection
		Code  string `json:"code"`
		Facts Facts  `json:"facts,omitzero"`
	}{
		ReportProjection: ReportProjection{
			Command: truncateFactText(projection.Command, 256),
			Message: truncateFactText(collapseRepeatedLines(projection.Message), 512),
		},
		Code:  truncateFactText(fields.Code, 64),
		Facts: fields.Facts,
	}
	data, err := json.Marshal(payload, jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return fmt.Sprintf("command=%s code=%s", payload.Command, payload.Code)
	}
	return string(data)
}

func collapseRepeatedLines(text string) string {
	lines := strings.Split(text, "\n")
	collapsed := lines[:0]
	for _, line := range lines {
		if len(collapsed) == 0 || collapsed[len(collapsed)-1] != line {
			collapsed = append(collapsed, line)
		}
	}
	return strings.Join(collapsed, "\n")
}

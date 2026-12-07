package cli

import (
	"encoding/json/v2"
	"testing"
)

func TestReportBodyRetainsStructuredInvalidUTF8Diagnostics(t *testing.T) {
	t.Parallel()
	encoded := EncodeFailure(OperationFailure{FailureFields: FailureFields{
		Code:  "install.failed",
		Facts: Facts{Failures: []ResolveFact{{Rejections: []RejectionFact{{Detail: "stderr \xfe"}}}}},
	}}, ReportProjection{Command: "install", Message: "installer \xff failed"})
	var body struct {
		Command string `json:"command"`
		Code    string `json:"code"`
		Message string `json:"message"`
		Facts   Facts  `json:"facts"`
	}
	if err := json.Unmarshal([]byte(encoded), &body); err != nil {
		t.Fatalf("report lost its JSON transport: %v; body: %q", err, encoded)
	}
	if body.Command != "install" || body.Code != "install.failed" {
		t.Fatalf("report lost command or failure identity: %+v", body)
	}
	if body.Message != "installer \ufffd failed" || body.Facts.Failures[0].Rejections[0].Detail != "stderr \ufffd" {
		t.Fatalf("report lost subprocess diagnostic text: %+v", body)
	}
}

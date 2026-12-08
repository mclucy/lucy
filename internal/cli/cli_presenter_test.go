package cli

import (
	"encoding/json/v2"
	"testing"
)

// A result document always carries warnings as an array, so a consumer can
// iterate without a nil guard.
func TestOutputWarningsAreAlwaysAnArray(t *testing.T) {
	t.Parallel()

	cmd, _, _ := newStreamCommand()
	output := NewOutput(cmd, newTestInvocation(), Operation)
	if output.Warnings() == nil {
		t.Fatal("Warnings() = nil, want an empty slice")
	}
	if len(output.Warnings()) != 0 {
		t.Fatalf("Warnings() = %v, want empty", output.Warnings())
	}

	document := struct {
		Warnings []string `json:"warnings"`
	}{Warnings: output.Warnings()}
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatalf("encode document: %v", err)
	}
	if got, want := string(data), `{"warnings":[]}`; got != want {
		t.Fatalf("encoded document = %s, want %s", got, want)
	}
}

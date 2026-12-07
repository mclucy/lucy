package cli

import (
	"encoding/json/v2"

	"github.com/mclucy/lucy/internal/union"
)

// Failure is the machine-readable classification of a command error.
//
//sumtype:decl
type Failure interface {
	isFailure()
	fields() FailureFields
}

type FailureFields struct {
	Schema  int      `json:"schema"`
	Code    string   `json:"code"`
	Title   string   `json:"title"`
	Details []string `json:"details"`
	Hint    string   `json:"hint,omitempty"`
	Facts   Facts    `json:"facts,omitzero"`
	Log     string   `json:"log"`
}

func (f FailureFields) fields() FailureFields { return f }

type (
	UsageFailure     struct{ FailureFields }
	CancelledFailure struct{ FailureFields }
	ResolveFailure   struct{ FailureFields }
	PanicFailure     struct{ FailureFields }
	OperationFailure struct{ FailureFields }
)

func (UsageFailure) isFailure()     {}
func (CancelledFailure) isFailure() {}
func (ResolveFailure) isFailure()   {}
func (PanicFailure) isFailure()     {}
func (OperationFailure) isFailure() {}

var failureVariants = union.New([]union.Variant[Failure]{
	{Kind: "usage", Zero: UsageFailure{}},
	{Kind: "cancelled", Zero: CancelledFailure{}},
	{Kind: "resolve", Zero: ResolveFailure{}},
	{Kind: "panic", Zero: PanicFailure{}},
	{Kind: "operation", Zero: OperationFailure{}},
}...)

var failureJSON = json.WithMarshalers(failureVariants.Marshalers())

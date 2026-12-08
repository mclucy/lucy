package version

// Expr is a boolean expression in disjunctive normal form: the outer slice is
// OR, the inner slice is AND. A nil or empty outer slice accepts every version.
type Expr [][]SubExpr

type SubExpr struct {
	Value    ResolvableVersion
	Operator Operator
}

// Negate returns the logical negation of the expression in disjunctive normal
// form. Negating a disjunction produces a conjunction of negated clauses, so
// the result is distributed back into OR-of-AND form.
func (exps Expr) Negate() Expr {
	if len(exps) == 0 {
		return Expr{{SubExpr{Operator: OpNever}}}
	}
	result := Expr{{}}
	for _, conjunction := range exps {
		if len(conjunction) == 0 {
			return Expr{{SubExpr{Operator: OpNever}}}
		}
		clause := make([]SubExpr, 0, len(conjunction))
		tautology := false
		for _, term := range conjunction {
			inverted, always := term.negated()
			if always {
				tautology = true
				break
			}
			clause = append(clause, inverted)
		}
		if tautology {
			continue
		}
		next := make(Expr, 0, len(result)*len(clause))
		for _, product := range result {
			for _, term := range clause {
				distributed := make([]SubExpr, 0, len(product)+1)
				distributed = append(distributed, product...)
				distributed = append(distributed, term)
				next = append(next, distributed)
			}
		}
		result = next
	}
	switch {
	case len(result) == 1 && len(result[0]) == 0:
		return nil
	case len(result) == 0:
		return Expr{{SubExpr{Operator: OpNever}}}
	default:
		return result
	}
}

// negated returns the logical complement of one term. always reports a term
// that is already true, whose negation contributes nothing to a conjunction.
func (term SubExpr) negated() (inverted SubExpr, always bool) {
	if term.Operator == OpNever || term.Value == nil {
		return SubExpr{}, true
	}
	return SubExpr{Value: term.Value, Operator: term.Operator.negate()}, false
}

type Operator uint8

const (
	OpEq Operator = iota
	OpNeq
	OpGt
	OpGte
	OpLt
	OpLte
	// OpNever is the canonical unsatisfiable term produced by negating an
	// unconstrained expression.
	OpNever
)

// operatorNegated marks a predicate that is the logical complement of its
// relation. Dialects with partial ordering need this separately from the
// relation itself: an incomparable operand satisfies a negated predicate but
// not the opposite relation parsed directly.
const operatorNegated Operator = 1 << 7

var (
	operatorWords = [...]string{
		"equal", "not equal", "greater than", "greater than or equal",
		"less than", "less than or equal", "never",
	}
	operatorSigns     = [...]string{"=", "!=", ">", ">=", "<", "<=", "!"}
	operatorOpposites = [...]Operator{
		OpNeq, OpEq, OpLte, OpLt, OpGte, OpGt, OpNever,
	}
)

// relation strips the complement marker and yields the parsed relation.
func (op Operator) relation() Operator {
	return op &^ operatorNegated
}

func (op Operator) valid() bool {
	return op.relation() < Operator(len(operatorWords))
}

func (op Operator) negated() bool {
	return op&operatorNegated != 0
}

// negate returns the logical complement of op. OpNever is its own complement.
func (op Operator) negate() Operator {
	if op.relation() == OpNever {
		return OpNever
	}
	return op ^ operatorNegated
}

// holds reports whether an ordered comparison satisfies the relation.
func (op Operator) holds(comparison int) bool {
	switch op.relation() {
	case OpEq:
		return comparison == 0
	case OpNeq:
		return comparison != 0
	case OpGt:
		return comparison > 0
	case OpGte:
		return comparison >= 0
	case OpLt:
		return comparison < 0
	case OpLte:
		return comparison <= 0
	case OpNever, operatorNegated:
		return false
	default:
		return false
	}
}

// unordered reports whether two operands that the dialect cannot order satisfy
// the relation. Only inclusive predicates match, and only by identity.
func (op Operator) unordered(equal bool) bool {
	switch op.relation() {
	case OpEq, OpGte, OpLte:
		return equal
	case OpNeq, OpGt, OpLt, OpNever, operatorNegated:
		return false
	default:
		return false
	}
}

func (op Operator) String() string {
	relation := op.relation()
	if relation >= Operator(len(operatorWords)) {
		return "unknown"
	}
	if op.negated() {
		relation = operatorOpposites[relation]
	}
	return operatorWords[relation]
}

func (op Operator) ToSign() string {
	relation := op.relation()
	if relation >= Operator(len(operatorSigns)) {
		return "unknown"
	}
	if op.negated() {
		relation = operatorOpposites[relation]
	}
	return operatorSigns[relation]
}

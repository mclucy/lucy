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
		trueClause := false
		for _, term := range conjunction {
			inverted, always := term.negated()
			if always {
				trueClause = true
				break
			}
			clause = append(clause, inverted)
		}
		if trueClause {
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

	if len(result) == 1 && len(result[0]) == 0 {
		return nil
	}
	if len(result) == 0 {
		return Expr{{SubExpr{Operator: OpNever}}}
	}
	return result
}

// negated returns the logical complement of one term. always reports a term
// that is already true, whose negation contributes nothing to a conjunction.
func (term SubExpr) negated() (inverted SubExpr, always bool) {
	if term.Operator == OpNever || term.Value == nil {
		return SubExpr{}, true
	}
	return SubExpr{
		Value:    term.Value,
		Operator: term.Operator.negate(),
	}, false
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

type operatorSpec struct {
	word     string
	sign     string
	opposite Operator
	// holds reports the predicate for an ordered comparison.
	holds func(comparison int) bool
	// unordered reports the predicate for operands the dialect cannot order.
	unordered func(equal bool) bool
}

var operatorTable = [...]operatorSpec{
	OpEq: {
		word:      "equal",
		sign:      "=",
		opposite:  OpNeq,
		holds:     func(comparison int) bool { return comparison == 0 },
		unordered: func(equal bool) bool { return equal },
	},
	OpNeq: {
		word:      "not equal",
		sign:      "!=",
		opposite:  OpEq,
		holds:     func(comparison int) bool { return comparison != 0 },
		unordered: func(bool) bool { return false },
	},
	OpGt: {
		word:      "greater than",
		sign:      ">",
		opposite:  OpLte,
		holds:     func(comparison int) bool { return comparison > 0 },
		unordered: func(bool) bool { return false },
	},
	OpGte: {
		word:      "greater than or equal",
		sign:      ">=",
		opposite:  OpLt,
		holds:     func(comparison int) bool { return comparison >= 0 },
		unordered: func(equal bool) bool { return equal },
	},
	OpLt: {
		word:      "less than",
		sign:      "<",
		opposite:  OpGte,
		holds:     func(comparison int) bool { return comparison < 0 },
		unordered: func(bool) bool { return false },
	},
	OpLte: {
		word:      "less than or equal",
		sign:      "<=",
		opposite:  OpGt,
		holds:     func(comparison int) bool { return comparison <= 0 },
		unordered: func(equal bool) bool { return equal },
	},
	OpNever: {
		word:      "never",
		sign:      "!",
		opposite:  OpNever,
		holds:     func(int) bool { return false },
		unordered: func(bool) bool { return false },
	},
}

func (op Operator) spec() (operatorSpec, bool) {
	relation := op &^ operatorNegated
	if relation >= Operator(len(operatorTable)) {
		return operatorSpec{}, false
	}
	return operatorTable[relation], true
}

func (op Operator) negated() bool {
	return op&operatorNegated != 0
}

// negate returns the logical complement of op. OpNever is its own complement.
func (op Operator) negate() Operator {
	if op&^operatorNegated == OpNever {
		return OpNever
	}
	return op ^ operatorNegated
}

func (op Operator) String() string {
	spec, ok := op.spec()
	if !ok {
		return "unknown"
	}
	if op.negated() {
		return operatorTable[spec.opposite].word
	}
	return spec.word
}

func (op Operator) ToSign() string {
	spec, ok := op.spec()
	if !ok {
		return "unknown"
	}
	if op.negated() {
		return operatorTable[spec.opposite].sign
	}
	return spec.sign
}

func (op Operator) Inverse() Operator {
	spec, ok := op.spec()
	if !ok {
		return op
	}
	return spec.opposite
}

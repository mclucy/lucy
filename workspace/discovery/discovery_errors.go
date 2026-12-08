package discovery

import "errors"

var errNotRegularFile = errors.New("discovery: artifact is not a regular file")

// SelectionError is the typed failure of a selection request. Outcome is one of
// the failure variants of SelectionOutcome; presentation derives its own
// guidance from it.
type SelectionError struct {
	Outcome SelectionOutcome
}

func (e *SelectionError) Error() string {
	if e == nil || e.Outcome == nil {
		return "server selection failed"
	}
	switch e.Outcome.(type) {
	case NoSelection:
		return "no server installation was found"
	case Selected:
		return "server selection failed"
	case AmbiguousSelection:
		return "multiple server installations satisfy the selection"
	case UnmatchedSelection:
		return "no installed server matches the requested filters"
	case MissingDeclaredSelection:
		return "the declared server installation is not installed"
	case InvalidSelection:
		return "no launchable server installation was found"
	case UnsupportedSelection:
		return "the selection request is not supported"
	}
	return "server selection failed"
}

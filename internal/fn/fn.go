package fn

// Ternary returns `a` if `v == true`, `b` if `v == false`.
//
// Do not use this in a loop or a performance-critical code path, as it may cause
// unnecessary evaluations of a and b.
func Ternary[T any](v bool, a T, b T) T {
	if v {
		return a
	}
	return b
}

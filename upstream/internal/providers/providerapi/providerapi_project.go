package providerapi

import "strconv"

// NumericProjectID accepts positive decimal IDs without a sign.
func NumericProjectID(name string) (int64, bool) {
	id, err := strconv.ParseUint(name, 10, 63)
	return int64(id), err == nil && id > 0
}

package fn

import (
	"bytes"
	"encoding/json/v2"
)

// SingleOrSlice represents a value that can be encoded as either:
//   - a single element: `T`
//   - or an array: `[]T`
//
// After unmarshalling, both forms are normalized into a slice shape.
// This type is intended for input-schema compatibility at decoding boundaries.
// Business logic should typically consume plain []T.
type SingleOrSlice[T any] []T

func (s *SingleOrSlice[T]) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if len(trimmed) == 0 {
		*s = nil
		return nil
	}
	if trimmed[0] != '[' {
		var single T
		if err := json.Unmarshal(data, &single); err != nil {
			return err
		}
		*s = []T{single}
		return nil
	}
	var multiple []T
	if err := json.Unmarshal(data, &multiple); err != nil {
		return err
	}
	*s = multiple
	return nil
}

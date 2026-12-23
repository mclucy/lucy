package curseforge

import (
	"errors"
	"fmt"
)

type ApiResponseError struct {
	StatusCode int
}

func (e ApiResponseError) Error() string {
	return fmt.Sprintf("curseforge: API returned status %d", e.StatusCode)
}

// HTTPStatus reports the API status so lookup retry policy can classify the
// failure without parsing its message.
func (e ApiResponseError) HTTPStatus() int {
	return e.StatusCode
}

var (
	ErrNoApiKey    = errors.New("curseforge: API key not configured")
	ErrApiResponse = func(statusCode int) error {
		return ApiResponseError{StatusCode: statusCode}
	}
)

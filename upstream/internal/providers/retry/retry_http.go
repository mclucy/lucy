package retry

import "github.com/mclucy/lucy/cache"

// AttemptFrom records the response status and the provider's requested delay
// even when reading a non-2xx body failed, so the status still classifies the
// failure.
func AttemptFrom(res *cache.BytesResponse, err error) Attempt {
	attempt := Attempt{Err: err}
	if res != nil {
		attempt.Status = res.StatusCode
		attempt.RetryAfter = RetryAfter(res.Header)
	}
	return attempt
}

// FinalError classifies a finished attempt. A transient status that asked for
// a delay becomes a ThrottledError so no caller retries it early. Any other
// status is passed to status, which returns the provider's status error; a nil
// status reports an ordinary StatusError.
func (a Attempt) FinalError(status func(int) error) error {
	if TransientStatus(a.Status) && a.RetryAfter > 0 {
		return &ThrottledError{
			Status:     a.Status,
			RetryAfter: a.RetryAfter,
		}
	}
	if status == nil {
		return &StatusError{Status: a.Status}
	}
	return status(a.Status)
}

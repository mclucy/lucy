package telemetry

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"
)

const (
	maxResponseBytes    = 1 << 20
	intakeLimitedReason = "intake_limited"
)

type wireRecord struct {
	ID      string         `json:"id"`
	Type    recordType     `json:"type"`
	Payload jsontext.Value `json:"payload"`
}

type wireRejection struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type wireResponse struct {
	Accepted *[]string       `json:"accepted"`
	Rejected []wireRejection `json:"rejected"`
}

// httpError classifies one failed HTTP attempt. uncertain means the server may
// have accepted the batch; a rejected response is the only confirmed failure.
type httpError struct {
	status       int
	detail       string
	retryable    bool
	batchInvalid bool
	throttled    bool
	uncertain    bool
}

func (failure *httpError) Error() string {
	if failure.status > 0 {
		return fmt.Sprintf("telemetry: server returned %d: %s", failure.status, failure.detail)
	}
	return "telemetry: request failed: " + failure.detail
}

func (c *Client) checkHealth(ctx context.Context) error {
	requestContext, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestContext, http.MethodGet, c.endpoint+"/health", nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", c.userAgent())
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("telemetry: health check returned %s", response.Status)
	}
	return nil
}

// recordAttempt accumulates one HTTP attempt. requestBytes is zero only when
// the request could not be built, which is not an attempt.
func (delta *TransportStats) recordAttempt(requestBytes int64, err error) {
	if requestBytes == 0 && err != nil {
		return
	}
	delta.Requests++
	delta.RequestBodyBytes += requestBytes
	delta.LastRequestBodyBytes = requestBytes
	switch failure, isHTTP := errors.AsType[*httpError](err); {
	case err == nil:
		delta.Succeeded++
	case isHTTP && !failure.uncertain:
		delta.RejectedRequests++
	default:
		delta.Uncertain++
	}
}

func (delta TransportStats) applyTo(state *persistedState) {
	state.Transport.Requests += delta.Requests
	state.Transport.RequestBodyBytes += delta.RequestBodyBytes
	if delta.Requests > 0 {
		state.Transport.LastRequestBodyBytes = delta.LastRequestBodyBytes
	}
	state.Transport.Succeeded += delta.Succeeded
	state.Transport.RejectedRequests += delta.RejectedRequests
	state.Transport.Uncertain += delta.Uncertain
	if delta.Throttles > 0 {
		state.Transport.Throttles = min(math.MaxInt64, state.Transport.Throttles+delta.Throttles)
	}
}

// uploadRecords posts one batch, retrying retryable failures with backoff.
func (c *Client) uploadRecords(
	ctx context.Context,
	body []byte,
) (accepted []string, rejected []wireRejection, delta TransportStats, err error) {
	if len(body) > maxRequestBytes {
		return nil, nil, delta, fmt.Errorf("telemetry: request body is %d bytes, limit %d", len(body), maxRequestBytes)
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		accepted, rejected, requestBytes, postErr := c.postOnce(ctx, body)
		delta.recordAttempt(requestBytes, postErr)
		if failure, isHTTP := errors.AsType[*httpError](postErr); isHTTP && failure.throttled {
			delta.Throttles++
		}
		if postErr == nil {
			return accepted, rejected, delta, nil
		}
		lastErr = postErr
		failure, isHTTP := errors.AsType[*httpError](postErr)
		if !isHTTP || !failure.retryable || attempt == maxAttempts || ctx.Err() != nil {
			return nil, nil, delta, postErr
		}
		delay := retryBackoff
		for range attempt - 1 {
			delay = min(delay*2, 2*time.Second)
		}
		if err := sleepContext(ctx, delay); err != nil {
			return nil, nil, delta, err
		}
	}
	return nil, nil, delta, lastErr
}

func (c *Client) postOnce(
	ctx context.Context,
	body []byte,
) (accepted []string, rejected []wireRejection, requestBytes int64, err error) {
	requestContext, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(
		requestContext,
		http.MethodPost,
		c.endpoint+"/v1/records",
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, nil, 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", c.userAgent())
	requestBytes = int64(len(body))
	response, err := c.http.Do(request)
	if err != nil {
		return nil, nil, requestBytes, &httpError{
			detail:    sanitizeErrorText(err),
			retryable: true,
			uncertain: true,
		}
	}
	defer response.Body.Close()
	responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if readErr != nil {
		failure := &httpError{
			detail:    "read response: " + sanitizeErrorText(readErr),
			retryable: true,
			uncertain: true,
		}
		if response.StatusCode == http.StatusTooManyRequests {
			failure.throttled = true
		}
		return nil, nil, requestBytes, failure
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail, _ := sanitizeText(string(responseBody), 256)
		detail = strings.Join(strings.Fields(detail), " ")
		if detail == "" {
			detail = response.Status
		}
		failure := &httpError{
			status:       response.StatusCode,
			detail:       detail,
			retryable:    retryableStatus(response.StatusCode),
			batchInvalid: response.StatusCode == http.StatusBadRequest,
		}
		if failure.retryable {
			failure.throttled = response.StatusCode == http.StatusTooManyRequests
			noteIntakeLimited(failure, responseBody)
		}
		return nil, nil, requestBytes, failure
	}
	if len(responseBody) > maxResponseBytes {
		return nil, nil, requestBytes, &httpError{detail: "response exceeds size limit", retryable: true, uncertain: true}
	}
	var decoded wireResponse
	if err := json.Unmarshal(responseBody, &decoded); err != nil {
		return nil, nil, requestBytes, &httpError{
			detail:    "invalid response: " + sanitizeErrorText(err),
			retryable: true,
			uncertain: true,
		}
	}
	if decoded.Accepted == nil {
		return nil, nil, requestBytes, &httpError{detail: "response omitted accepted ids", retryable: true, uncertain: true}
	}
	accepted = make([]string, 0, len(*decoded.Accepted))
	for _, raw := range *decoded.Accepted {
		id, err := normalizeUUID(raw)
		if err != nil {
			return nil, nil, requestBytes, &httpError{
				detail:    "response contained an invalid accepted id",
				retryable: true,
				uncertain: true,
			}
		}
		accepted = append(accepted, id)
	}
	rejected = make([]wireRejection, 0, len(decoded.Rejected))
	for _, raw := range decoded.Rejected {
		id, err := normalizeUUID(raw.ID)
		if err != nil {
			return nil, nil, requestBytes, &httpError{
				detail:    "response contained an invalid rejected id",
				retryable: true,
				uncertain: true,
			}
		}
		reason, _ := sanitizeText(raw.Reason, 128)
		rejected = append(rejected, wireRejection{ID: id, Reason: strings.Join(strings.Fields(reason), " ")})
	}
	return accepted, rejected, requestBytes, nil
}

// noteIntakeLimited recognizes only the known intake_limited rejection reason
// on a retryable response. It leaves rejection status and the queue unchanged.
func noteIntakeLimited(failure *httpError, body []byte) {
	var decoded wireResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return
	}
	for _, rejection := range decoded.Rejected {
		if strings.TrimSpace(rejection.Reason) == intakeLimitedReason {
			failure.throttled = true
			return
		}
	}
}

func retryableStatus(status int) bool {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return status >= 500
}

func (c *Client) userAgent() string {
	if c.version == "" {
		return "lucy-telemetry"
	}
	return "lucy-telemetry/" + c.version
}

func sleepContext(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

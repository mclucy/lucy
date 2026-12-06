package telemetry

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (roundTrip roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

type truncatedBody struct {
	remaining string
}

func (body *truncatedBody) Read(buffer []byte) (int, error) {
	if body.remaining == "" {
		return 0, errors.New("truncated response body")
	}
	count := copy(buffer, body.remaining)
	body.remaining = body.remaining[count:]
	return count, nil
}

func (body *truncatedBody) Close() error { return nil }

func testHTTPResponse(status int, statusText string, body io.ReadCloser) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     statusText,
		Header:     make(http.Header),
		Body:       body,
	}
}

func TestFlushThrottleForUnreadableResponse(t *testing.T) {
	t.Setenv(EnvironmentVariable, "")
	const maxAttempts = 2
	tests := []struct {
		name          string
		status        int
		statusText    string
		wantThrottles int64
	}{
		{
			name:          "429 counts as throttle",
			status:        http.StatusTooManyRequests,
			statusText:    "429 Too Many Requests",
			wantThrottles: maxAttempts,
		},
		{
			name:          "other statuses do not",
			status:        http.StatusInternalServerError,
			statusText:    "500 Internal Server Error",
			wantThrottles: 0,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, time.November, 18, 12, 0, 0, 0, time.UTC)
			posts := 0
			transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
				switch {
				case request.Method == http.MethodGet && request.URL.Path == "/health":
					return testHTTPResponse(http.StatusOK, "200 OK", io.NopCloser(strings.NewReader("{}"))), nil
				case request.Method == http.MethodPost && request.URL.Path == "/v1/records":
					posts++
					return testHTTPResponse(test.status, test.statusText, &truncatedBody{remaining: `{"accepted":["`}), nil
				default:
					return nil, fmt.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
				}
			})
			client, err := New(Config{
				Directory:  t.TempDir(),
				Endpoint:   "http://127.0.0.1:1",
				Channel:    "alpha",
				Now:        func() time.Time { return now },
				HTTPClient: &http.Client{Transport: transport},
				Limits: Limits{
					MaxAttempts:  maxAttempts,
					RetryBackoff: time.Millisecond,
					MaxBatches:   1,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()

			submission, err := client.RecordEvent(t.Context(), Event{
				InvocationID:     "22222222-2222-4222-8222-222222222222",
				Operation:        "java list",
				DurationMeasured: true,
				Outcome:          OutcomeSuccess,
			})
			if err != nil {
				t.Fatalf("record event: %v", err)
			}
			if !submission.Queued {
				t.Fatalf("event was not queued: %+v", submission)
			}

			result, err := client.Flush(t.Context())
			if err != nil {
				t.Fatalf("flush: %v", err)
			}
			if posts != maxAttempts {
				t.Fatalf("POST attempts = %d, want %d retryable attempts", posts, maxAttempts)
			}
			if result.Attempted != 1 || result.Remaining != 1 {
				t.Fatalf("flush result = %+v, want one attempted and one remaining", result)
			}
			if result.Skipped {
				t.Fatalf("flush was skipped: %+v", result)
			}

			stats, err := client.Stats(t.Context())
			if err != nil {
				t.Fatalf("stats: %v", err)
			}
			if stats.Queue.Records != 1 || stats.Queue.Events != 1 {
				t.Fatalf("queue = %+v, want one untouched event", stats.Queue)
			}
			if stats.Transport.Requests != maxAttempts {
				t.Fatalf("transport requests = %d, want %d", stats.Transport.Requests, maxAttempts)
			}
			if stats.Transport.Uncertain != maxAttempts {
				t.Fatalf("transport uncertain = %d, want %d", stats.Transport.Uncertain, maxAttempts)
			}
			if stats.Transport.Throttles != test.wantThrottles {
				t.Fatalf("transport throttles = %d, want %d", stats.Transport.Throttles, test.wantThrottles)
			}
			if stats.Transport.RejectedRequests != 0 || stats.Transport.Succeeded != 0 {
				t.Fatalf("transport outcomes = %+v, want no success or rejection", stats.Transport)
			}
		})
	}
}

func TestUploadReleasesStateLockAroundNetwork(t *testing.T) {
	t.Setenv(EnvironmentVariable, "")
	now := time.Date(2026, time.November, 18, 12, 0, 0, 0, time.UTC)
	uploadStarted := make(chan struct{})
	releaseUpload := make(chan struct{})
	var startOnce sync.Once
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/health":
			return testHTTPResponse(http.StatusOK, "200 OK", io.NopCloser(strings.NewReader("{}"))), nil
		case request.Method == http.MethodPost && request.URL.Path == "/v1/records":
			body, err := io.ReadAll(request.Body)
			if err != nil {
				return nil, err
			}
			var payload struct {
				Records []struct {
					ID string `json:"id"`
				} `json:"records"`
			}
			if err := json.Unmarshal(body, &payload); err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(payload.Records))
			for _, record := range payload.Records {
				ids = append(ids, record.ID)
			}
			startOnce.Do(func() { close(uploadStarted) })
			<-releaseUpload
			encoded, err := json.Marshal(ids)
			if err != nil {
				return nil, err
			}
			response := fmt.Sprintf(`{"accepted":%s,"rejected":[]}`, encoded)
			return testHTTPResponse(http.StatusOK, "200 OK", io.NopCloser(strings.NewReader(response))), nil
		default:
			return nil, fmt.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
	})
	client, err := New(Config{
		Directory:  t.TempDir(),
		Endpoint:   "http://127.0.0.1:1",
		Channel:    "alpha",
		Now:        func() time.Time { return now },
		HTTPClient: &http.Client{Transport: transport},
		Limits: Limits{
			MaxAttempts:  1,
			MaxBatches:   1,
			FlushTimeout: 5 * time.Second,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	first, err := client.RecordEvent(t.Context(), Event{
		InvocationID:     "22222222-2222-4222-8222-222222222222",
		Operation:        "add",
		DurationMeasured: true,
		Outcome:          OutcomeSuccess,
	})
	if err != nil || !first.Queued {
		t.Fatalf("first event: submission=%+v err=%v", first, err)
	}

	flushDone := make(chan error, 1)
	go func() {
		_, flushErr := client.Flush(t.Context())
		flushDone <- flushErr
	}()
	select {
	case <-uploadStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}

	second, err := client.RecordEvent(t.Context(), Event{
		InvocationID:     "33333333-3333-4333-8333-333333333333",
		Operation:        "install",
		DurationMeasured: true,
		Outcome:          OutcomeSuccess,
	})
	if err != nil || !second.Queued {
		t.Fatalf("event enqueued during upload: submission=%+v err=%v", second, err)
	}
	if _, err := client.Enabled(t.Context()); err != nil {
		t.Fatalf("enabled query during upload: %v", err)
	}
	if _, err := client.Stats(t.Context()); err != nil {
		t.Fatalf("stats query during upload: %v", err)
	}

	disabled := make(chan error, 1)
	go func() {
		disabled <- client.SetEnabled(t.Context(), false)
	}()
	select {
	case err := <-disabled:
		t.Fatalf("opt-out returned before the upload finished: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(releaseUpload)
	if err := <-flushDone; err != nil {
		t.Fatalf("flush: %v", err)
	}
	if err := <-disabled; err != nil {
		t.Fatalf("disable: %v", err)
	}
	stats, err := client.Stats(t.Context())
	if err != nil {
		t.Fatalf("stats after opt-out: %v", err)
	}
	if stats.Enabled || stats.Queue.Records != 0 {
		t.Fatalf("opt-out did not purge the queue: stats=%+v", stats)
	}
}

func TestFlushPersistsFailureAfterDeadline(t *testing.T) {
	t.Setenv(EnvironmentVariable, "")
	now := time.Date(2026, time.November, 18, 12, 30, 0, 0, time.UTC)
	postStarted := make(chan struct{})
	var startOnce sync.Once
	transport := roundTripFunc(func(request *http.Request) (*http.Response, error) {
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/health":
			return testHTTPResponse(http.StatusOK, "200 OK", io.NopCloser(strings.NewReader("{}"))), nil
		case request.Method == http.MethodPost && request.URL.Path == "/v1/records":
			startOnce.Do(func() { close(postStarted) })
			<-request.Context().Done()
			return nil, request.Context().Err()
		default:
			return nil, fmt.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
	})
	client, err := New(Config{
		Directory:  t.TempDir(),
		Endpoint:   "http://127.0.0.1:1",
		Channel:    "alpha",
		Now:        func() time.Time { return now },
		HTTPClient: &http.Client{Transport: transport},
		Limits: Limits{
			MaxAttempts:  1,
			MaxBatches:   1,
			FlushTimeout: 150 * time.Millisecond,
			LockWait:     500 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if _, err := client.RecordEvent(t.Context(), Event{
		InvocationID:     "44444444-4444-4444-8444-444444444444",
		Operation:        "update",
		DurationMeasured: true,
		Outcome:          OutcomeSuccess,
	}); err != nil {
		t.Fatal(err)
	}

	flushDone := make(chan error, 1)
	go func() {
		_, flushErr := client.Flush(t.Context())
		flushDone <- flushErr
	}()
	select {
	case <-postStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}

	// Hold the state slot past the flush deadline. The outcome transaction must
	// still persist the cooldown instead of inheriting the expired flush context.
	client.sem <- struct{}{}
	time.Sleep(300 * time.Millisecond)
	<-client.sem

	if err := <-flushDone; err != nil {
		t.Fatalf("flush after deadline: %v", err)
	}
	stats, err := client.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if stats.CooldownUntil.IsZero() {
		t.Fatalf("cooldown not persisted after deadline: %+v", stats)
	}
	if stats.LastError == "" {
		t.Fatalf("last error not persisted after deadline: %+v", stats)
	}

	result, err := client.Flush(t.Context())
	if err != nil {
		t.Fatalf("second flush: %v", err)
	}
	if !result.Skipped || result.Reason != SkipCooldown {
		t.Fatalf("second flush did not honor cooldown: %+v", result)
	}
}

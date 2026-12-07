// Package openai provides a typed HTTP client for the OpenAI AI gateway.
//
// The client speaks the gateway's /embeddings and /responses
// endpoints. It retries transient rate-limit and upstream failures and bounds
// the number of concurrently in-flight HTTP requests per client.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultHTTPTimeout    = 5 * time.Minute
	defaultMaxConcurrent  = 8
	maxAttempts           = 5
	initialRetryBackoff   = 100 * time.Millisecond
	maxRetryBackoff       = 5 * time.Second
	errorBodySnippetLimit = 200
)

// Client is an OpenAI API client. It is safe for concurrent use.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	// sem bounds in-flight HTTP requests; tests in this package may resize it.
	sem chan struct{}
}

// NewClient returns a client for baseURL, which must include the API version
// prefix (for example https://api.openai.com/v1). A nil httpClient uses a
// client with a 5-minute timeout.
func NewClient(baseURL, apiKey string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		httpClient: httpClient,
		sem:        make(chan struct{}, defaultMaxConcurrent),
	}
}

// do sends one JSON POST to path and returns the body of a successful
// response, retrying transient failures up to maxAttempts total attempts.
func (c *Client) do(ctx context.Context, path string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("openai: encode %s request: %w", path, err)
	}
	url := c.baseURL + path

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		status, header, respBody, err := c.send(ctx, url, body)
		if err != nil {
			return nil, err
		}
		if status >= http.StatusOK && status < http.StatusMultipleChoices {
			return respBody, nil
		}

		apiErr := fmt.Errorf("openai: POST %s: HTTP %d: %s", url, status, errorBodySnippet(respBody))
		if !isRetryableStatus(status) {
			return nil, apiErr
		}
		lastErr = apiErr
		if attempt == maxAttempts {
			break
		}

		delay := retryBackoff(attempt)
		if d, ok := parseRetryAfter(header.Get("Retry-After")); ok {
			delay = d
		}
		if err := sleepContext(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

// postJSON encodes request, POSTs it to path, and decodes the response into
// response.
func (c *Client) postJSON(ctx context.Context, path string, request, response any) error {
	body, err := c.do(ctx, path, request)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, response); err != nil {
		return fmt.Errorf("openai: decode %s response: %w", path, err)
	}
	return nil
}

// send performs one HTTP attempt while holding the client's concurrency slot.
func (c *Client) send(ctx context.Context, url string, body []byte) (int, http.Header, []byte, error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return 0, nil, nil, ctx.Err()
	}
	defer func() { <-c.sem }()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, fmt.Errorf("openai: build POST %s: %w", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("openai: POST %s: %w", url, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("openai: read POST %s response: %w", url, err)
	}
	return resp.StatusCode, resp.Header, respBody, nil
}

func isRetryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// retryBackoff returns jittered exponential backoff for a failed attempt.
// attempt is 1-based: 100ms after the first failure, doubling to a 5s cap,
// with +/-25% jitter.
func retryBackoff(attempt int) time.Duration {
	base := initialRetryBackoff
	for i := 1; i < attempt; i++ {
		base *= 2
		if base >= maxRetryBackoff {
			base = maxRetryBackoff
			break
		}
	}
	jitter := 0.75 + rand.Float64()*0.5
	return time.Duration(float64(base) * jitter)
}

// parseRetryAfter parses a Retry-After header value in either integer seconds
// or HTTP-date form. A past HTTP-date or a negative seconds value yields zero.
func parseRetryAfter(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds < 0 {
			seconds = 0
		}
		return time.Duration(seconds) * time.Second, true
	}
	if at, err := http.ParseTime(value); err == nil {
		delay := time.Until(at)
		if delay < 0 {
			delay = 0
		}
		return delay, true
	}
	return 0, false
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

func errorBodySnippet(body []byte) string {
	snippet := strings.TrimSpace(string(body))
	if snippet == "" {
		return "(empty body)"
	}
	if len(snippet) > errorBodySnippetLimit {
		snippet = snippet[:errorBodySnippetLimit] + "..."
	}
	return snippet
}

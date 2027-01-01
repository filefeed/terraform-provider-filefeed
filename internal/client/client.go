// Package client is a small client for the FileFeed REST API. It holds only the
// routes that the Terraform provider needs.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultBaseURL is the production API.
	DefaultBaseURL = "https://api.sftpsync.io"

	// APIVersion pins the response shapes this client reads. Without the header
	// the API answers with the default version of the workspace, which can be older.
	APIVersion = "2026-05-25"

	maxResponseBytes = 32 << 20
	maxAttempts      = 6
	maxRetryWait     = 60 * time.Second
)

// roleClientAdmin is the role of a user who sees only some connections.
const roleClientAdmin = "client_admin"

// Client calls the FileFeed API with the API key of one user.
type Client struct {
	baseURL   string
	apiKey    string
	userAgent string
	http      *http.Client

	accountLock sync.Mutex
	account     *Account

	// retryBase is the first wait between two attempts. Tests make it short.
	retryBase time.Duration
}

// New returns a client. It refuses a base URL that would send the API key over
// plain HTTP to another machine.
func New(baseURL, apiKey, userAgent string) (*Client, error) {
	if apiKey == "" {
		return nil, errors.New("the API key is empty")
	}
	if strings.TrimSpace(apiKey) != apiKey {
		return nil, errors.New("the API key starts or ends with a space or a line break")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("%q is not a URL", baseURL)
	}
	switch parsed.Scheme {
	case "https":
	case "http":
		switch parsed.Hostname() {
		case "localhost", "127.0.0.1", "::1":
		default:
			return nil, errors.New("the API address must use https, or the API key would be sent in clear text")
		}
	default:
		return nil, fmt.Errorf("%q must start with https://", baseURL)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return nil, errors.New("the API address must be a plain address, with no user, query or fragment")
	}

	return &Client{
		baseURL:   strings.TrimRight(baseURL, "/"),
		apiKey:    apiKey,
		userAgent: userAgent,
		retryBase: time.Second,
		http: &http.Client{
			Timeout: 90 * time.Second,
			// The API does not redirect. Go would send the x-api-key header on to
			// the new host, so a redirect is an answer here and never followed.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// Error is an answer of the API that is not a success.
type Error struct {
	Status  int
	Code    string
	Message string
	Method  string
	Path    string
}

func (e *Error) Error() string {
	text := e.Message
	if text == "" {
		text = http.StatusText(e.Status)
	}
	if e.Code != "" {
		text = fmt.Sprintf("%s (code %s)", text, e.Code)
	}
	return fmt.Sprintf("%s %s answered %d: %s", e.Method, e.Path, e.Status, text)
}

// MayHaveWorked is true when a request that creates something failed in a way that
// does not say whether the API did the work: no answer came, or a server error.
// A gateway error with a message is the API itself, and it says what happened.
func MayHaveWorked(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		return true
	}
	own := apiErr.Message != "" && (apiErr.Status == http.StatusBadGateway || apiErr.Status == http.StatusServiceUnavailable)
	return apiErr.Status >= http.StatusInternalServerError && !own
}

// IsNotFound is true when the API answered 404.
func IsNotFound(err error) bool {
	var apiErr *Error
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

// IsProduction is true for the production API.
func (c *Client) IsProduction() bool { return c.baseURL == DefaultBaseURL }

// do sends one request and decodes the answer into out, when out is not nil.
//
// An answer of 429 means that the request was not processed, so every method is
// sent again after the wait the API asks for. A gateway error can come after the
// work was done, so only a method that is safe to repeat is sent again.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("encode the request: %w", err)
		}
	}

	for attempt := 1; ; attempt++ {
		status, header, raw, err := c.send(ctx, method, path, payload)
		switch {
		case err != nil:
			if method != http.MethodGet || attempt >= maxAttempts || ctx.Err() != nil {
				return fmt.Errorf("%s %s: %w", method, path, err)
			}
		case status >= 200 && status < 300:
			if out == nil {
				return nil
			}
			if err := json.Unmarshal(raw, out); err != nil {
				return fmt.Errorf("%s %s: the answer is not the JSON this provider expects: %w", method, path, err)
			}
			return nil
		default:
			retry := status == http.StatusTooManyRequests ||
				(method == http.MethodGet && (status == http.StatusBadGateway ||
					status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout))
			if !retry || attempt >= maxAttempts {
				return apiError(method, path, status, raw)
			}
		}

		timer := time.NewTimer(c.wait(attempt, header))
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%s %s: %w", method, path, ctx.Err())
		case <-timer.C:
		}
	}
}

func (c *Client) send(ctx context.Context, method, path string, payload []byte) (int, http.Header, []byte, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("x-api-key", c.apiKey)
	req.Header.Set("FileFeed-Version", APIVersion)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBytes))
	if err != nil {
		return 0, nil, nil, err
	}
	return res.StatusCode, res.Header, raw, nil
}

// wait is how long to wait before the next attempt. The API names its limits
// (short, medium, long), and a limited answer can carry one Retry-After per name.
func (c *Client) wait(attempt int, header http.Header) time.Duration {
	wait := c.retryBase << (attempt - 1)
	for name, values := range header {
		if !strings.HasPrefix(name, "Retry-After") || len(values) == 0 {
			continue
		}
		if seconds, err := strconv.Atoi(values[0]); err == nil && seconds > 0 {
			wait = max(wait, time.Duration(seconds)*time.Second)
		}
	}
	return min(wait, maxRetryWait)
}

// apiError reads the error body of the API. `message` is one string or a list.
func apiError(method, path string, status int, raw []byte) error {
	result := &Error{Status: status, Method: method, Path: path}
	var body struct {
		Message json.RawMessage `json:"message"`
		Code    string          `json:"code"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return result
	}
	result.Code = body.Code
	var one string
	var many []string
	if json.Unmarshal(body.Message, &one) == nil {
		result.Message = one
	} else if json.Unmarshal(body.Message, &many) == nil {
		result.Message = strings.Join(many, "; ")
	}
	return result
}

// pathWithID puts an id at the end of a path. An id comes from the state or from
// `terraform import`, so an empty one or a dot segment must not reach a URL:
// it would address another route.
func pathWithID(prefix, id string) (string, error) {
	if id == "" || id == "." || id == ".." {
		return "", fmt.Errorf("%q is not an id", id)
	}
	return prefix + "/" + url.PathEscape(id), nil
}

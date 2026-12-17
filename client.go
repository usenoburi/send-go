// Package noburisend is the client of the Noburi Send transactional email API.
//
//	client, err := noburisend.New("ps_live_...")
//	email, err := client.Emails.Send(ctx, noburisend.Params{
//		"from":    "Acme <hello@acme.com>",
//		"to":      "jane@example.com",
//		"subject": "Hi",
//		"html":    "<p>Hi</p>",
//	})
//
// Responses are the JSON of the API as it is, as Object (a map). The package has no dependency
// besides the standard library.
package noburisend

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the production API.
const DefaultBaseURL = "https://send.noburi.space"

// Object is a JSON object as the API returns it.
type Object = map[string]any

// Params are the fields of a request body, or the query of a list call.
type Params = map[string]any

// Client talks to the API. It is safe for concurrent use.
type Client struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
	maxRetries int

	Emails    *EmailsService
	Domains   *DomainsService
	Templates *TemplatesService
	Webhooks  *WebhooksService
	Files     *FilesService
}

// Option configures New.
type Option func(*Client)

// WithBaseURL points the client at another API host (default DefaultBaseURL).
func WithBaseURL(url string) Option {
	return func(c *Client) { c.baseURL = strings.TrimRight(url, "/") }
}

// WithHTTPClient uses your own http.Client (proxy, transport, timeout).
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.httpClient = h } }

// WithMaxRetries sets how many times a safe request is retried (default 2, 0 turns retries off).
func WithMaxRetries(n int) Option {
	return func(c *Client) { c.maxRetries = max(0, n) }
}

// New builds a client. With an empty apiKey it reads NOBURI_SEND_API_KEY, then PULSESEND_API_KEY;
// the base URL is read from NOBURI_SEND_BASE_URL, then PULSESEND_BASE_URL.
func New(apiKey string, opts ...Option) (*Client, error) {
	if apiKey == "" {
		apiKey = env("NOBURI_SEND_API_KEY", "PULSESEND_API_KEY")
	}
	if apiKey == "" {
		return nil, errors.New("noburisend: pass an API key or set NOBURI_SEND_API_KEY")
	}
	c := &Client{
		apiKey:     apiKey,
		baseURL:    strings.TrimRight(firstNonEmpty(env("NOBURI_SEND_BASE_URL", "PULSESEND_BASE_URL"), DefaultBaseURL), "/"),
		httpClient: &http.Client{Timeout: 30 * time.Second},
		maxRetries: 2,
	}
	for _, opt := range opts {
		opt(c)
	}
	c.Emails = &EmailsService{resource{c, "/emails"}}
	c.Domains = &DomainsService{resource{c, "/domains"}}
	c.Templates = &TemplatesService{resource{c, "/templates"}}
	c.Webhooks = &WebhooksService{resource{c, "/webhooks"}}
	c.Files = &FilesService{c}
	return c, nil
}

// CallOption changes one call.
type CallOption func(*callOptions)

type callOptions struct{ idempotencyKey string }

// WithIdempotencyKey sets the Idempotency-Key header of a write call. Send and Batch generate one
// when you give none, so that a retry never sends twice.
func WithIdempotencyKey(key string) CallOption {
	return func(o *callOptions) { o.idempotencyKey = key }
}

type request struct {
	method         string
	path           string
	query          Params
	body           []byte
	contentType    string
	idempotencyKey string
	retryable      bool
}

func jsonRequest(method, path string, body any, o ...CallOption) (request, error) {
	r := request{method: method, path: path}
	var opts callOptions
	for _, apply := range o {
		apply(&opts)
	}
	r.idempotencyKey = opts.idempotencyKey
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return r, fmt.Errorf("noburisend: encode body: %w", err)
		}
		r.body, r.contentType = b, "application/json"
	}
	return r, nil
}

// do sends a request and decodes the JSON answer into out (nil to discard it). Only a request
// that is safe to repeat is retried: reads, and writes that carry an idempotency key.
func (c *Client) do(ctx context.Context, r request, out any) error {
	canRetry := r.retryable || r.idempotencyKey != ""
	for attempt := 0; ; attempt++ {
		last := attempt >= c.maxRetries || !canRetry
		resp, err := c.send(ctx, r)
		if err != nil {
			if ctx.Err() != nil || last {
				return &ConnectionError{Err: err}
			}
			if err := sleep(ctx, backoff(attempt, 0)); err != nil {
				return &ConnectionError{Err: err}
			}
			continue
		}
		data, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out == nil || resp.StatusCode == http.StatusNoContent || len(data) == 0 {
				return nil
			}
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("noburisend: decode response: %w", err)
			}
			return nil
		}
		if readErr != nil {
			if last {
				return &ConnectionError{Err: readErr}
			}
			if err := sleep(ctx, backoff(attempt, 0)); err != nil {
				return &ConnectionError{Err: err}
			}
			continue
		}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500) && !last {
			if err := sleep(ctx, backoff(attempt, retryAfter(resp))); err != nil {
				return &ConnectionError{Err: err}
			}
			continue
		}
		return toError(resp, data)
	}
}

func (c *Client) send(ctx context.Context, r request) (*http.Response, error) {
	u := c.baseURL + "/api/v1" + r.path
	if q := encodeQuery(r.query); q != "" {
		u += "?" + q
	}
	var body io.Reader
	if r.body != nil {
		body = bytes.NewReader(r.body)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "noburi-send-go/"+Version)
	if r.contentType != "" {
		req.Header.Set("Content-Type", r.contentType)
	}
	if r.idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", r.idempotencyKey)
	}
	return c.httpClient.Do(req)
}

func toError(resp *http.Response, data []byte) error {
	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Code    string `json:"code"`
			Message string `json:"message"`
			Param   string `json:"param"`
			DocURL  string `json:"doc_url"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &payload) // not JSON: keep the defaults below
	e := payload.Error
	return &APIError{
		Status:     resp.StatusCode,
		Type:       firstNonEmpty(e.Type, "api_error"),
		Code:       firstNonEmpty(e.Code, "unknown"),
		Message:    firstNonEmpty(e.Message, "HTTP "+strconv.Itoa(resp.StatusCode)),
		Param:      e.Param,
		DocURL:     e.DocURL,
		RequestID:  resp.Header.Get("X-Request-Id"),
		RetryAfter: retryAfter(resp),
	}
}

func retryAfter(resp *http.Response) time.Duration {
	seconds, err := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64)
	if err != nil || seconds < 0 {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}

// backoff waits what the server asked for (at most 30 s), else an exponential delay with jitter.
func backoff(attempt int, asked time.Duration) time.Duration {
	if asked > 0 {
		return min(asked, 30*time.Second)
	}
	d := min(time.Duration(float64(500*time.Millisecond)*math.Pow(2, float64(attempt))), 8*time.Second)
	return time.Duration(float64(d) * (0.75 + mrand.Float64()*0.5))
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func encodeQuery(p Params) string {
	keys := make([]string, 0, len(p))
	for k, v := range p {
		if v != nil {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	q := url.Values{}
	for _, k := range keys {
		q.Set(k, fmt.Sprint(p[k]))
	}
	return q.Encode()
}

func newIdempotencyKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func env(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

package noburisend

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient(t *testing.T, handler http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := New("ps_test_key", append([]Option{WithBaseURL(srv.URL)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestNewNeedsAKey(t *testing.T) {
	t.Setenv("NOBURI_SEND_API_KEY", "")
	t.Setenv("PULSESEND_API_KEY", "")
	if _, err := New(""); err == nil {
		t.Fatal("expected an error without a key")
	}
	t.Setenv("PULSESEND_API_KEY", "ps_live_old")
	if _, err := New(""); err != nil {
		t.Fatalf("legacy variable should work: %v", err)
	}
}

func TestSendHeadersAndBody(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/emails" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer ps_test_key" {
			t.Errorf("authorization = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "noburi-send-go/"+Version {
			t.Errorf("user agent = %q", got)
		}
		if r.Header.Get("Idempotency-Key") == "" {
			t.Error("a key should be generated")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["subject"] != "Hi" {
			t.Errorf("body = %v", body)
		}
		writeJSON(w, 200, `{"id":"em_1","status":"queued"}`)
	})
	email, err := c.Emails.Send(context.Background(), Params{"subject": "Hi"})
	if err != nil {
		t.Fatal(err)
	}
	if email["id"] != "em_1" {
		t.Errorf("email = %v", email)
	}
}

func TestGivenIdempotencyKeyWins(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Idempotency-Key"); got != "order-42" {
			t.Errorf("key = %q", got)
		}
		writeJSON(w, 200, `{}`)
	})
	if _, err := c.Emails.Send(context.Background(), Params{}, WithIdempotencyKey("order-42")); err != nil {
		t.Fatal(err)
	}
}

func TestBatchSendsAnArray(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/emails/batch" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 2 {
			t.Errorf("body = %v, err = %v", body, err)
		}
		writeJSON(w, 200, `{"object":"list","data":[{"id":"em_1"},{"id":"em_2"}]}`)
	})
	out, err := c.Emails.Batch(context.Background(), []Params{{"to": "a@x.com"}, {"to": "b@x.com"}})
	if err != nil || out["object"] != "list" {
		t.Fatalf("out = %v, err = %v", out, err)
	}
}

func TestErrorsAreTyped(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{401, ErrAuthentication}, {402, ErrInsufficientCredits}, {403, ErrPermission},
		{404, ErrNotFound}, {409, ErrIdempotency}, {422, ErrValidation}, {429, ErrRateLimit},
	}
	for _, tc := range cases {
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Request-Id", "req_9")
			w.Header().Set("Retry-After", "7")
			writeJSON(w, tc.status, `{"error":{"type":"validation_error","code":"invalid_to","message":"bad","param":"to","doc_url":"https://docs.send.noburi.space/x"}}`)
		}, WithMaxRetries(0))
		_, err := c.Emails.Get(context.Background(), "em_1")
		if !errors.Is(err, tc.want) {
			t.Errorf("status %d: %v should match %v", tc.status, err, tc.want)
		}
		var api *APIError
		if !errors.As(err, &api) || api.Param != "to" || api.Code != "invalid_to" || api.RequestID != "req_9" ||
			api.DocURL == "" || api.RetryAfter != 7*time.Second {
			t.Errorf("status %d: fields = %+v", tc.status, api)
		}
	}
}

func TestNonJSONErrorKeepsDefaults(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 400, `<html>`)
	})
	_, err := c.Emails.Get(context.Background(), "em_1")
	var api *APIError
	if !errors.As(err, &api) || api.Status != 400 || api.Type != "api_error" || api.Code != "unknown" {
		t.Fatalf("err = %v", err)
	}
}

func TestRetriesOnlyWhenSafe(t *testing.T) {
	var calls atomic.Int32
	failThenOK := func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			writeJSON(w, 503, `{"error":{"type":"api_error","code":"unavailable","message":"later"}}`)
			return
		}
		writeJSON(w, 200, `{"id":"em_1"}`)
	}

	c := newTestClient(t, failThenOK)
	if _, err := c.Emails.Get(context.Background(), "em_1"); err != nil || calls.Load() != 2 {
		t.Fatalf("a read should retry: err = %v, calls = %d", err, calls.Load())
	}

	calls.Store(0)
	if _, err := c.Domains.Create(context.Background(), Params{"name": "acme.com"}); err == nil || calls.Load() != 1 {
		t.Fatalf("a write without a key must not retry: err = %v, calls = %d", err, calls.Load())
	}

	calls.Store(0)
	if _, err := c.Emails.Send(context.Background(), Params{}); err != nil || calls.Load() != 2 {
		t.Fatalf("a send carries a key and should retry: err = %v, calls = %d", err, calls.Load())
	}
}

func TestConnectionErrorAndCancel(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {}, WithMaxRetries(0))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Emails.Get(ctx, "em_1")
	var conn *ConnectionError
	if !errors.As(err, &conn) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestPaginationWalksEveryPage(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("cursor") {
		case "":
			writeJSON(w, 200, `{"data":[{"id":"1"},{"id":"2"}],"has_more":true,"next_cursor":"c2"}`)
		case "c2":
			writeJSON(w, 200, `{"data":[{"id":"3"}],"has_more":false}`)
		default:
			t.Errorf("cursor = %q", r.URL.Query().Get("cursor"))
		}
	})
	var ids []string
	for item, err := range c.Emails.All(context.Background(), Params{"limit": 2}) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, item["id"].(string))
	}
	if strings.Join(ids, ",") != "1,2,3" {
		t.Fatalf("ids = %v", ids)
	}
}

func TestNoContentAndActions(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			w.WriteHeader(204)
		case r.URL.Path == "/api/v1/webhooks/wh_1/rotate-secret":
			writeJSON(w, 200, `{"secret":"whsec_new"}`)
		case r.URL.Path == "/api/v1/emails/em_1/cancel":
			writeJSON(w, 200, `{"status":"canceled"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	ctx := context.Background()
	if out, err := c.Domains.Delete(ctx, "dom_1"); err != nil || out != nil {
		t.Fatalf("out = %v, err = %v", out, err)
	}
	if out, err := c.Webhooks.RotateSecret(ctx, "wh_1"); err != nil || out["secret"] != "whsec_new" {
		t.Fatalf("out = %v, err = %v", out, err)
	}
	if out, err := c.Emails.Cancel(ctx, "em_1"); err != nil || out["status"] != "canceled" {
		t.Fatalf("out = %v, err = %v", out, err)
	}
}

func TestFileUploadIsMultipart(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			t.Errorf("content type = %q", r.Header.Get("Content-Type"))
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(file)
		if header.Filename != "a.txt" || string(data) != "hello" || r.FormValue("content_type") != "text/plain" {
			t.Errorf("file = %q %q", header.Filename, data)
		}
		writeJSON(w, 200, `{"id":"file_1"}`)
	})
	out, err := c.Files.Create(context.Background(), "a.txt", strings.NewReader("hello"), "text/plain")
	if err != nil || out["id"] != "file_1" {
		t.Fatalf("out = %v, err = %v", out, err)
	}
}

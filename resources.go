package noburisend

import (
	"bytes"
	"context"
	"io"
	"iter"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
)

// List is one page of a list call.
type List struct {
	Object     string   `json:"object"`
	Data       []Object `json:"data"`
	HasMore    bool     `json:"has_more"`
	NextCursor string   `json:"next_cursor"`
}

// resource holds the calls every collection shares.
type resource struct {
	c    *Client
	path string
}

func (r resource) call(ctx context.Context, req request, err error) (Object, error) {
	if err != nil {
		return nil, err
	}
	var out Object
	if err := r.c.do(ctx, req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// List returns one page. Params: "limit", "cursor" and the filters of the endpoint.
func (r resource) List(ctx context.Context, params Params) (*List, error) {
	return listPage(ctx, r.c, r.path, params)
}

// All walks every item, fetching the next page when needed. Stop the loop to stop fetching.
func (r resource) All(ctx context.Context, params Params) iter.Seq2[Object, error] {
	return iterate(ctx, r.c, r.path, params)
}

func (r resource) Get(ctx context.Context, id string) (Object, error) {
	req := request{method: http.MethodGet, path: r.path + "/" + url.PathEscape(id), retryable: true}
	return r.call(ctx, req, nil)
}

func (r resource) Create(ctx context.Context, params Params, opts ...CallOption) (Object, error) {
	req, err := jsonRequest(http.MethodPost, r.path, params, opts...)
	return r.call(ctx, req, err)
}

func (r resource) Update(ctx context.Context, id string, params Params) (Object, error) {
	req, err := jsonRequest(http.MethodPatch, r.path+"/"+url.PathEscape(id), params)
	return r.call(ctx, req, err)
}

// Delete removes the object and returns the answer of the API (nil when there is none).
func (r resource) Delete(ctx context.Context, id string) (Object, error) {
	req := request{method: http.MethodDelete, path: r.path + "/" + url.PathEscape(id)}
	return r.call(ctx, req, nil)
}

// post sends an action on one object: POST <path>/<id>/<action>.
func (r resource) post(ctx context.Context, id, action string, body any) (Object, error) {
	req, err := jsonRequest(http.MethodPost, r.path+"/"+url.PathEscape(id)+"/"+action, body)
	return r.call(ctx, req, err)
}

func (r resource) read(ctx context.Context, id, sub string) (Object, error) {
	req := request{method: http.MethodGet, path: r.path + "/" + url.PathEscape(id) + "/" + sub, retryable: true}
	return r.call(ctx, req, nil)
}

func listPage(ctx context.Context, c *Client, path string, params Params) (*List, error) {
	var page List
	err := c.do(ctx, request{method: http.MethodGet, path: path, query: params, retryable: true}, &page)
	if err != nil {
		return nil, err
	}
	return &page, nil
}

func iterate(ctx context.Context, c *Client, path string, params Params) iter.Seq2[Object, error] {
	return func(yield func(Object, error) bool) {
		query := Params{}
		for k, v := range params {
			query[k] = v
		}
		for {
			page, err := listPage(ctx, c, path, query)
			if err != nil {
				yield(nil, err)
				return
			}
			for _, item := range page.Data {
				if !yield(item, nil) {
					return
				}
			}
			if !page.HasMore || page.NextCursor == "" {
				return
			}
			query["cursor"] = page.NextCursor
		}
	}
}

// EmailsService is /emails.
type EmailsService struct{ resource }

// Send queues one email. A key is generated when you give none, so a retry never sends twice.
func (s *EmailsService) Send(ctx context.Context, params Params, opts ...CallOption) (Object, error) {
	req, err := jsonRequest(http.MethodPost, "/emails", params, withDefaultKey(opts)...)
	return s.call(ctx, req, err)
}

// Create is Send.
func (s *EmailsService) Create(ctx context.Context, params Params, opts ...CallOption) (Object, error) {
	return s.Send(ctx, params, opts...)
}

// Batch queues up to 100 emails at once. Attachments are not supported in a batch.
func (s *EmailsService) Batch(ctx context.Context, emails []Params, opts ...CallOption) (Object, error) {
	req, err := jsonRequest(http.MethodPost, "/emails/batch", emails, withDefaultKey(opts)...)
	return s.call(ctx, req, err)
}

// Reschedule changes the send time of a scheduled email.
func (s *EmailsService) Reschedule(ctx context.Context, id string, params Params) (Object, error) {
	return s.Update(ctx, id, params)
}

// Cancel cancels a scheduled email.
func (s *EmailsService) Cancel(ctx context.Context, id string) (Object, error) {
	return s.post(ctx, id, "cancel", nil)
}

func (s *EmailsService) Attachments(ctx context.Context, id string) (Object, error) {
	return s.read(ctx, id, "attachments")
}

// withDefaultKey puts a generated key in front, so one given by the caller wins.
func withDefaultKey(opts []CallOption) []CallOption {
	return append([]CallOption{WithIdempotencyKey(newIdempotencyKey())}, opts...)
}

// DomainsService is /domains.
type DomainsService struct{ resource }

// Verify asks the API to check the DNS records of a domain.
func (s *DomainsService) Verify(ctx context.Context, id string) (Object, error) {
	return s.post(ctx, id, "verify", nil)
}

// TemplatesService is /templates.
type TemplatesService struct{ resource }

func (s *TemplatesService) Publish(ctx context.Context, id string) (Object, error) {
	return s.post(ctx, id, "publish", nil)
}

// Render renders a template with data. Pass version 0 for the published one.
func (s *TemplatesService) Render(ctx context.Context, id string, data Params, version int) (Object, error) {
	body := Params{}
	if data != nil {
		body["data"] = data
	}
	if version > 0 {
		body["version"] = version
	}
	return s.post(ctx, id, "render", body)
}

func (s *TemplatesService) Versions(ctx context.Context, id string) (Object, error) {
	return s.read(ctx, id, "versions")
}

// WebhooksService is /webhooks.
type WebhooksService struct{ resource }

func (s *WebhooksService) RotateSecret(ctx context.Context, id string) (Object, error) {
	return s.post(ctx, id, "rotate-secret", nil)
}

// Test sends a webhook.test event to the endpoint.
func (s *WebhooksService) Test(ctx context.Context, id string) (Object, error) {
	return s.post(ctx, id, "test", nil)
}

// FilesService is /files.
type FilesService struct{ c *Client }

// Create uploads a file (multipart). Reference it later in an email by its file_... id.
// contentType may be empty.
func (s *FilesService) Create(ctx context.Context, filename string, content io.Reader, contentType string) (Object, error) {
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="file"; filename=`+strconv.Quote(filename))
	header.Set("Content-Type", contentType)
	part, err := w.CreatePart(header)
	if err == nil {
		_, err = io.Copy(part, content)
	}
	if err == nil {
		err = w.WriteField("content_type", contentType)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return nil, err
	}
	var out Object
	req := request{method: http.MethodPost, path: "/files", body: buf.Bytes(), contentType: w.FormDataContentType()}
	if err := s.c.do(ctx, req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *FilesService) List(ctx context.Context, params Params) (*List, error) {
	return listPage(ctx, s.c, "/files", params)
}

func (s *FilesService) All(ctx context.Context, params Params) iter.Seq2[Object, error] {
	return iterate(ctx, s.c, "/files", params)
}

func (s *FilesService) Get(ctx context.Context, id string) (Object, error) {
	var out Object
	req := request{method: http.MethodGet, path: "/files/" + url.PathEscape(id), retryable: true}
	if err := s.c.do(ctx, req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *FilesService) Delete(ctx context.Context, id string) (Object, error) {
	var out Object
	req := request{method: http.MethodDelete, path: "/files/" + url.PathEscape(id)}
	if err := s.c.do(ctx, req, &out); err != nil {
		return nil, err
	}
	return out, nil
}

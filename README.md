# Noburi Send for Go

Official Go client for [Noburi Send](https://send.noburi.space), the transactional email API. No dependency besides the standard library, `context.Context` on every call, Go 1.23+.

```bash
go get github.com/usenoburi/send-go
```

## Send an email

```go
package main

import (
	"context"
	"fmt"
	"log"

	noburisend "github.com/usenoburi/send-go"
)

func main() {
	client, err := noburisend.New("") // reads NOBURI_SEND_API_KEY
	if err != nil {
		log.Fatal(err)
	}

	email, err := client.Emails.Send(context.Background(), noburisend.Params{
		"from":    "Acme <hello@acme.com>",
		"to":      "jane@example.com",
		"subject": "Your verification code",
		"html":    "<p>Your code is <strong>482913</strong></p>",
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(email["id"])
}
```

Responses are the JSON of the API as it is (`noburisend.Object`, a `map[string]any`).

## Idempotency and retries

`Emails.Send` and `Emails.Batch` generate an `Idempotency-Key` when you give none, so a retry never sends twice. Pass your own to tie a send to something in your system:

```go
client.Emails.Send(ctx, params, noburisend.WithIdempotencyKey("order-42"))
```

Reads and writes that carry a key are retried on a network error, a 429 or a 5xx (2 retries by default, `WithMaxRetries(0)` turns it off), honouring `Retry-After`. Other writes are never retried.

## Lists

```go
for email, err := range client.Emails.All(ctx, noburisend.Params{"limit": 50}) {
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(email["id"])
}
```

`List` returns one page, `All` walks every page.

## Errors

Every API error is an `*noburisend.APIError` with `Status`, `Type`, `Code`, `Message`, `Param`, `DocURL`, `RequestID` and `RetryAfter`. Match a kind with `errors.Is`:

```go
_, err := client.Emails.Get(ctx, "em_missing")
switch {
case errors.Is(err, noburisend.ErrNotFound):
case errors.Is(err, noburisend.ErrRateLimit):
	var api *noburisend.APIError
	errors.As(err, &api)
	time.Sleep(api.RetryAfter)
}
```

Kinds: `ErrAuthentication`, `ErrInsufficientCredits`, `ErrPermission`, `ErrNotFound`, `ErrIdempotency`, `ErrValidation`, `ErrRateLimit`. A network failure or a cancelled context is a `*noburisend.ConnectionError`.

## Webhooks

Verify the raw body, before any JSON parsing:

```go
func handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	event, err := noburisend.ConstructEvent(body, r.Header.Get(noburisend.SignatureHeader), os.Getenv("NOBURI_WEBHOOK_SECRET"))
	if err != nil {
		http.Error(w, "invalid signature", http.StatusBadRequest)
		return
	}
	fmt.Println(event["type"])
}
```

Signatures older than 5 minutes are refused (`ConstructEventWithTolerance` changes that).

## Services

`Emails` (`Send`, `Batch`, `Get`, `List`, `All`, `Reschedule`, `Cancel`, `Attachments`), `Domains` (`Verify`), `Templates` (`Publish`, `Render`, `Versions`), `Webhooks` (`RotateSecret`, `Test`) and `Files`. The collections also have `Create`, `Get`, `Update`, `Delete`, `List` and `All`.

## Options

`WithBaseURL`, `WithHTTPClient` (proxy, transport, timeout) and `WithMaxRetries`. `NOBURI_SEND_BASE_URL` sets the base URL. The old `PULSESEND_API_KEY` and `PULSESEND_BASE_URL` still work.

MIT licence.

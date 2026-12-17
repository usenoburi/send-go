package noburisend

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader is the header that carries the signature: t=<unix>,v1=<hex>, an HMAC-SHA256
// of "<t>.<raw body>".
const SignatureHeader = "X-PulseSend-Signature"

// DefaultTolerance is how old a signature may be.
const DefaultTolerance = 5 * time.Minute

var now = time.Now

// ConstructEvent checks the signature of a webhook delivery and returns the parsed event. Pass
// the body exactly as received, before any JSON parsing. It returns ErrInvalidSignature when the
// header is missing or malformed, the signature does not match, or the timestamp is too old.
func ConstructEvent(payload []byte, header, secret string) (Object, error) {
	return ConstructEventWithTolerance(payload, header, secret, DefaultTolerance)
}

// ConstructEventWithTolerance is ConstructEvent with your own maximum age.
func ConstructEventWithTolerance(payload []byte, header, secret string, tolerance time.Duration) (Object, error) {
	if header == "" {
		return nil, ErrInvalidSignature
	}
	parts := map[string]string{}
	for _, part := range strings.Split(header, ",") {
		key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		parts[key] = value
	}
	timestamp, err := strconv.ParseInt(parts["t"], 10, 64)
	signature := parts["v1"]
	if err != nil || signature == "" {
		return nil, ErrInvalidSignature
	}
	age := now().Sub(time.Unix(timestamp, 0))
	if age < 0 {
		age = -age
	}
	if age > tolerance {
		return nil, ErrInvalidSignature
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(timestamp, 10) + "."))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return nil, ErrInvalidSignature
	}

	var event Object
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil, err
	}
	return event, nil
}

// VerifySignature is the same check as ConstructEvent, as a boolean.
func VerifySignature(payload []byte, header, secret string) bool {
	_, err := ConstructEvent(payload, header, secret)
	return err == nil
}

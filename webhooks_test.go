package noburisend

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"testing"
	"time"
)

const testSecret = "whsec_test"

var testPayload = []byte(`{"type":"email.delivered","data":{"id":"em_1"}}`)

func sign(payload []byte, secret string, at time.Time) string {
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(payload)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

func TestConstructEventAcceptsAValidSignature(t *testing.T) {
	event, err := ConstructEvent(testPayload, sign(testPayload, testSecret, time.Now()), testSecret)
	if err != nil {
		t.Fatal(err)
	}
	if event["type"] != "email.delivered" {
		t.Fatalf("event = %v", event)
	}
}

func TestConstructEventRejects(t *testing.T) {
	cases := map[string]string{
		"missing":         "",
		"malformed":       "nonsense",
		"no timestamp":    "v1=abc",
		"no signature":    "t=" + strconv.FormatInt(time.Now().Unix(), 10),
		"wrong secret":    sign(testPayload, "other", time.Now()),
		"too old":         sign(testPayload, testSecret, time.Now().Add(-10*time.Minute)),
		"too far ahead":   sign(testPayload, testSecret, time.Now().Add(10*time.Minute)),
		"tampered header": "t=1,v1=" + hex.EncodeToString([]byte("x")),
	}
	for name, header := range cases {
		if _, err := ConstructEvent(testPayload, header, testSecret); !errors.Is(err, ErrInvalidSignature) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if VerifySignature(append([]byte{' '}, testPayload...), sign(testPayload, testSecret, time.Now()), testSecret) {
		t.Error("a changed body must not verify")
	}
}

func TestToleranceIsConfigurable(t *testing.T) {
	header := sign(testPayload, testSecret, time.Now().Add(-10*time.Minute))
	if _, err := ConstructEventWithTolerance(testPayload, header, testSecret, time.Hour); err != nil {
		t.Fatal(err)
	}
}

func TestSignatureMatchesTheServerFormula(t *testing.T) {
	// Fixed vector: HMAC-SHA256("whsec_test", "1700000000.<payload>").
	fixed := time.Unix(1700000000, 0)
	old := now
	now = func() time.Time { return fixed }
	defer func() { now = old }()
	header := sign(testPayload, testSecret, fixed)
	if !VerifySignature(testPayload, header, testSecret) {
		t.Fatal("expected the signature to verify")
	}
}

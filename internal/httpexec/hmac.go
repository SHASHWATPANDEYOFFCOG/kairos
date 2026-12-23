package httpexec

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// SignatureHeader carries `t=<unix>,v1=<hex HMAC-SHA256(secret, t + "." + body)>`.
const SignatureHeader = "Kairos-Signature"

// MaxSignatureAge is how old a timestamp receivers accept (architecture §6.8).
const MaxSignatureAge = 5 * time.Minute

// Signer signs callbacks with the tenant's current secret.
type Signer struct{ secret []byte }

// NewSigner wraps a secret.
func NewSigner(secret []byte) *Signer { return &Signer{secret: secret} }

func mac(secret []byte, ts int64, body []byte) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(strconv.FormatInt(ts, 10)))
	m.Write([]byte("."))
	m.Write(body)
	return m.Sum(nil)
}

// Sign returns the header value. The timestamp is part of the MAC, so a
// captured request cannot be replayed with a fresh timestamp.
func (s *Signer) Sign(now time.Time, body []byte) string {
	ts := now.Unix()
	return fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(mac(s.secret, ts, body)))
}

// Verification errors.
var (
	ErrBadSignatureHeader = errors.New("httpexec: malformed signature header")
	ErrSignatureMismatch  = errors.New("httpexec: signature mismatch")
	ErrSignatureExpired   = errors.New("httpexec: signature timestamp outside tolerance")
)

// Verify is the receiver side (also shipped as a snippet in docs/webhooks.md).
// secrets holds every currently valid secret, so a receiver keeps working
// during the 24 h rotation overlap. Comparison is constant-time.
func Verify(header string, body []byte, secrets [][]byte, now time.Time) error {
	var ts int64
	var sigs [][]byte
	for part := range strings.SplitSeq(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return ErrBadSignatureHeader
		}
		switch k {
		case "t":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return ErrBadSignatureHeader
			}
			ts = n
		case "v1":
			b, err := hex.DecodeString(v)
			if err != nil {
				return ErrBadSignatureHeader
			}
			sigs = append(sigs, b)
		}
	}
	if ts == 0 || len(sigs) == 0 {
		return ErrBadSignatureHeader
	}
	age := now.Sub(time.Unix(ts, 0))
	if age > MaxSignatureAge || age < -MaxSignatureAge {
		return ErrSignatureExpired
	}
	for _, secret := range secrets {
		want := mac(secret, ts, body)
		for _, got := range sigs {
			if hmac.Equal(want, got) {
				return nil
			}
		}
	}
	return ErrSignatureMismatch
}

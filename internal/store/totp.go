package store

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	totpPeriod    = 30
	totpDigits    = 6
	totpModulo    = 1_000_000
	totpSecretLen = 20
	// TOTPIssuer is the issuer label embedded in otpauth:// URIs.
	TOTPIssuer = "orchestra-node"
)

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateTOTPSecret generates 20 random bytes encoded as uppercase unpadded Base32.
func GenerateTOTPSecret() (string, error) {
	raw := make([]byte, totpSecretLen)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate TOTP secret: %w", err)
	}
	return base32NoPad.EncodeToString(raw), nil
}

// TOTPURI formats an otpauth://totp/ URI compatible with standard authenticator apps.
func TOTPURI(issuer, username, secret string) string {
	return fmt.Sprintf("otpauth://totp/%s:%s?secret=%s&issuer=%s",
		url.PathEscape(issuer), url.PathEscape(username), secret, url.QueryEscape(issuer))
}

// TOTPCode computes the 6-digit RFC 6238 HMAC-SHA1 code for secret at time at.
func TOTPCode(secret string, at time.Time) (string, error) {
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return "", err
	}
	return totpCodeForStep(key, at.Unix()/totpPeriod), nil
}

// VerifyTOTP checks code against secret within a ±1 30-second step window using
// constant-time comparison, returning the matched time step on success.
func VerifyTOTP(secret, code string, now time.Time) (int64, bool) {
	clean := strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(strings.TrimSpace(code))
	if len(clean) != totpDigits {
		return 0, false
	}
	for i := 0; i < len(clean); i++ {
		if clean[i] < '0' || clean[i] > '9' {
			return 0, false
		}
	}
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return 0, false
	}

	curStep := now.Unix() / totpPeriod
	var matchedStep int64
	matched := false
	for delta := int64(-1); delta <= 1; delta++ {
		step := curStep + delta
		if step < 0 {
			continue
		}
		expected := totpCodeForStep(key, step)
		if subtle.ConstantTimeCompare([]byte(clean), []byte(expected)) == 1 {
			matchedStep = step
			matched = true
		}
	}
	return matchedStep, matched
}

func decodeTOTPSecret(secret string) ([]byte, error) {
	norm := strings.ToUpper(strings.TrimRight(strings.TrimSpace(secret), "="))
	if norm == "" {
		return nil, errors.New("empty TOTP secret")
	}
	key, err := base32NoPad.DecodeString(norm)
	if err != nil {
		return nil, fmt.Errorf("decode TOTP secret: %w", err)
	}
	if len(key) == 0 {
		return nil, errors.New("empty TOTP secret")
	}
	return key, nil
}

func totpCodeForStep(key []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	bin := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", bin%totpModulo)
}

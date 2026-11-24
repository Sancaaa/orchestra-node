package store

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

func TestTOTPRFC6238Vectors(t *testing.T) {
	// Official RFC 6238 Appendix B SHA-1 seed: ASCII "12345678901234567890" (20 bytes).
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))

	// Expected 6-digit codes are the last 6 digits of the RFC 6238 8-digit SHA-1 test vectors.
	vectors := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	}

	for _, tc := range vectors {
		at := time.Unix(tc.unix, 0).UTC()
		got, err := TOTPCode(secret, at)
		if err != nil {
			t.Fatalf("TOTPCode(%d): %v", tc.unix, err)
		}
		if got != tc.want {
			t.Errorf("TOTPCode(%d) = %q, want %q", tc.unix, got, tc.want)
		}
		step, ok := VerifyTOTP(secret, got, at)
		if !ok || step != tc.unix/30 {
			t.Errorf("VerifyTOTP(%d): step=%d ok=%v, want step=%d ok=true", tc.unix, step, ok, tc.unix/30)
		}
	}
}

func TestTOTPWindowAndFormatting(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret: %v", err)
	}
	if len(secret) != 32 || strings.Contains(secret, "=") {
		t.Fatalf("unexpected generated secret format: %q (len=%d)", secret, len(secret))
	}

	now := time.Date(2026, 11, 24, 12, 0, 15, 0, time.UTC)
	curStep := now.Unix() / 30

	prevCode, _ := TOTPCode(secret, now.Add(-30*time.Second))
	curCode, _ := TOTPCode(secret, now)
	nextCode, _ := TOTPCode(secret, now.Add(30*time.Second))
	tooOld, _ := TOTPCode(secret, now.Add(-60*time.Second))
	tooNew, _ := TOTPCode(secret, now.Add(60*time.Second))

	// Previous, current, and next steps are accepted.
	if step, ok := VerifyTOTP(secret, prevCode, now); !ok || step != curStep-1 {
		t.Errorf("prev step: step=%d ok=%v, want %d/true", step, ok, curStep-1)
	}
	if step, ok := VerifyTOTP(secret, curCode, now); !ok || step != curStep {
		t.Errorf("cur step: step=%d ok=%v, want %d/true", step, ok, curStep)
	}
	if step, ok := VerifyTOTP(secret, nextCode, now); !ok || step != curStep+1 {
		t.Errorf("next step: step=%d ok=%v, want %d/true", step, ok, curStep+1)
	}

	// Spaces and dashes are stripped before verifying.
	formatted := curCode[:3] + " " + curCode[3:]
	if step, ok := VerifyTOTP(secret, formatted, now); !ok || step != curStep {
		t.Errorf("spaced code %q: step=%d ok=%v", formatted, step, ok)
	}
	dashed := curCode[:3] + "-" + curCode[3:]
	if step, ok := VerifyTOTP(secret, dashed, now); !ok || step != curStep {
		t.Errorf("dashed code %q: step=%d ok=%v", dashed, step, ok)
	}

	// Steps outside ±1 are rejected.
	if _, ok := VerifyTOTP(secret, tooOld, now); ok && tooOld != prevCode && tooOld != curCode && tooOld != nextCode {
		t.Errorf("code 2 steps behind should be rejected")
	}
	if _, ok := VerifyTOTP(secret, tooNew, now); ok && tooNew != prevCode && tooNew != curCode && tooNew != nextCode {
		t.Errorf("code 2 steps ahead should be rejected")
	}

	// Invalid codes and secrets are rejected.
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12345a", "12.345"} {
		if _, ok := VerifyTOTP(secret, bad, now); ok {
			t.Errorf("bad code %q should be rejected", bad)
		}
	}
	if _, ok := VerifyTOTP("", curCode, now); ok {
		t.Error("empty secret should be rejected")
	}
	if _, ok := VerifyTOTP("!!!not-base32!!!", curCode, now); ok {
		t.Error("invalid base32 secret should be rejected")
	}
}

func TestTOTPURI(t *testing.T) {
	got := TOTPURI("orchestra-node", "alice", "JBSWY3DPEHPK3PXP")
	want := "otpauth://totp/orchestra-node:alice?secret=JBSWY3DPEHPK3PXP&issuer=orchestra-node"
	if got != want {
		t.Fatalf("TOTPURI = %q, want %q", got, want)
	}
}

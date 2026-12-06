package service

import (
	"testing"
	"time"
)

func TestTOTPCodeAtRFCVectors(t *testing.T) {
	// RFC 4226 附录 D / RFC 6238 附录 B：ASCII "12345678901234567890" 的 Base32
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1234567890, "005924"},
	}
	for _, testCase := range cases {
		got, err := TOTPCodeAt(secret, time.Unix(testCase.unix, 0))
		if err != nil {
			t.Fatalf("unix=%d error: %v", testCase.unix, err)
		}
		if got != testCase.want {
			t.Fatalf("unix=%d got %s want %s", testCase.unix, got, testCase.want)
		}
	}
}

func TestNormalizeTOTPSecret(t *testing.T) {
	for _, input := range []string{"gezdgnbvgy3tqojqgezdgnbvgy3tqojq", "GEZD GNBV GY3T QOJQ GEZD GNBV GY3T QOJQ", "GEZD-GNBV-GY3T-QOJQ-GEZD-GNBV-GY3T-QOJQ"} {
		if _, err := NormalizeTOTPSecret(input); err != nil {
			t.Fatalf("input %q should normalize: %v", input, err)
		}
	}
	for _, input := range []string{"", "!!!!", "abc"} {
		if _, err := NormalizeTOTPSecret(input); err == nil {
			t.Fatalf("input %q should be rejected", input)
		}
	}
}

func TestTOTPCandidates(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	codes, err := TOTPCandidates(secret, time.Unix(1111111109, 0))
	if err != nil {
		t.Fatalf("candidates error: %v", err)
	}
	if len(codes) != 3 {
		t.Fatalf("want 3 candidates, got %d", len(codes))
	}
	if codes[1] != "081804" {
		t.Fatalf("current window = %s, want 081804", codes[1])
	}
	if codes[0] == codes[1] || codes[1] == codes[2] {
		t.Fatalf("candidates should differ: %v", codes)
	}
}

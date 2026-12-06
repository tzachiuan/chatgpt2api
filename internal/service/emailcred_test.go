package service

import (
	"strings"
	"testing"
)

func TestParseCredentialsFormats(t *testing.T) {
	token := "eyJhbGciOiJSUzI1NiJ9." + strings.Repeat("a", 220) + ".signature-part"
	text := strings.Join([]string{
		"# 注释行应被忽略",
		"user1@example.com----pass-one----GEZDGNBVGY3TQOJQ----https://mail.example.com/a",
		"user2@example.com----pass-two----GEZDGNBVGY3TQOJQ----" + token,
		"user3@example.com----pass-three----GEZDGNBVGY3TQOJQ",
		"user4@example.com---pass-four---GEZDGNBVGY3TQOJQ",
		"user5@example.com-----pass-five-----GEZDGNBVGY3TQOJQ",
	}, "\n")
	items, issues, err := ParseCredentials(text)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if len(items) != 5 {
		t.Fatalf("want 5 items, got %d", len(items))
	}
	if items[0].MailURL != "https://mail.example.com/a" {
		t.Fatalf("mail url not parsed: %+v", items[0])
	}
	if items[1].AccessToken != token {
		t.Fatalf("token not parsed")
	}
	if items[2].TOTP != "GEZDGNBVGY3TQOJQ" {
		t.Fatalf("totp not parsed")
	}
	if items[3].Password != "pass-four" {
		t.Fatalf("three-dash fallback failed: %q", items[3].Password)
	}
	if items[4].Password != "pass-five" {
		t.Fatalf("dash-run fallback failed: %q", items[4].Password)
	}
}

func TestParseCredentialsFifthField(t *testing.T) {
	text := "u@example.com----pw----GEZDGNBVGY3TQOJQ----eyJhbGciOiJSUzI1NiJ9." + strings.Repeat("b", 220) + ".sig----refresh-token-value"
	items, issues, err := ParseCredentials(text)
	if err != nil || len(issues) != 0 || len(items) != 1 {
		t.Fatalf("parse failed: err=%v issues=%+v items=%d", err, issues, len(items))
	}
	if items[0].RefreshToken != "refresh-token-value" {
		t.Fatalf("refresh token not parsed: %+v", items[0])
	}
}

func TestParseCredentialsIssues(t *testing.T) {
	text := strings.Join([]string{
		"bad-line-without-separator",
		"not-an-email----pw----GEZDGNBVGY3TQOJQ",
		"user@example.com----" + strings.Repeat("p", 513) + "----GEZDGNBVGY3TQOJQ",
		"user2@example.com----pw----GEZDGNBVGY3TQOJQ----not-a-token",
		"user3@example.com----pw----GEZDGNBVGY3TQOJQ",
		"USER3@example.com----pw----GEZDGNBVGY3TQOJQ",
	}, "\n")
	items, issues, err := ParseCredentials(text)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	codes := make([]string, 0, len(issues))
	for _, issue := range issues {
		codes = append(codes, issue.Code)
	}
	want := []string{"line_invalid_separator", "email_invalid", "password_invalid", "fourth_unknown"}
	if strings.Join(codes, ",") != strings.Join(want, ",") {
		t.Fatalf("issues = %v, want %v", codes, want)
	}
	if len(items) != 2 {
		t.Fatalf("want 2 valid items, got %d", len(items))
	}
	if !items[1].Duplicate {
		t.Fatalf("case-insensitive duplicate not detected")
	}
}

func TestParseCredentialsLimits(t *testing.T) {
	if _, _, err := ParseCredentials(strings.Repeat("x", credMaxBytes+1)); err == nil {
		t.Fatalf("oversized text should fail")
	}
	var builder strings.Builder
	for index := 0; index < credMaxLines+1; index++ {
		builder.WriteString("u@example.com----pw----GEZDGNBVGY3TQOJQ\n")
	}
	if _, _, err := ParseCredentials(builder.String()); err == nil {
		t.Fatalf("too many lines should fail")
	}
}

func TestMaskEmail(t *testing.T) {
	if got := maskEmail("alice@example.com"); got != "a***@example.com" {
		t.Fatalf("maskEmail = %q", got)
	}
	if got := maskEmail("broken"); got != "***" {
		t.Fatalf("maskEmail broken = %q", got)
	}
}

package service

import (
	"errors"
	"regexp"
	"strings"
)

// 邮箱批量导入的行解析：邮箱 / 密码 / 2FA 密钥 [/ 邮箱链接或 access_token [/ refresh_token 或邮箱链接]]
//
// 与 DSH 插件 scripts/auth-worker.py 的 parse_credentials 行为对齐：
// 优先用四个连字符分隔，不足三段时退化为三个连字符，再退化为三个以上连字符；
// 第四段若为 http(s) 链接则只记录不抓取，否则按 access_token 处理。

const (
	credMaxBytes = 1 << 20 // 1MB
	credMaxLines = 1000
	credMaxToken = 8192
)

var (
	credEmailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	credDashPattern  = regexp.MustCompile(`-{3,}`)
	credJWTLike      = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)
)

// Credential 是解析出的一行导入凭据（内存态，不落明文日志）。
type Credential struct {
	Line         int
	Email        string
	Password     string
	TOTP         string
	MailURL      string
	AccessToken  string
	RefreshToken string
	Duplicate    bool
}

// CredentialIssue 描述某一行为什么被拒绝。
type CredentialIssue struct {
	Line   int    `json:"line"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

var (
	ErrCredentialTextTooLarge  = errors.New("导入文本超过 1MB 限制")
	ErrCredentialTooManyLines  = errors.New("单次最多 1000 行")
	ErrCredentialBatchTooLarge = errors.New("批量行数超过上限")
)

// IsImportInputError 判断是否为调用方可修正的入参问题（用于返回 400）。
func IsImportInputError(err error) bool {
	return errors.Is(err, ErrCredentialTextTooLarge) ||
		errors.Is(err, ErrCredentialTooManyLines) ||
		errors.Is(err, ErrCredentialBatchTooLarge)
}

// ParseCredentials 解析整段文本；返回可处理的条目与逐行问题，条目不包含被拒行。
func ParseCredentials(text string) ([]Credential, []CredentialIssue, error) {
	if len(text) > credMaxBytes {
		return nil, nil, ErrCredentialTextTooLarge
	}
	text = strings.TrimPrefix(text, "\ufeff")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > credMaxLines {
		return nil, nil, ErrCredentialTooManyLines
	}
	seen := make(map[string]struct{}, len(lines))
	items := make([]Credential, 0, len(lines))
	issues := make([]CredentialIssue, 0)
	for index, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		lineNo := index + 1
		item, issue := parseCredentialLine(lineNo, line)
		if issue != nil {
			issues = append(issues, *issue)
			continue
		}
		key := strings.ToLower(item.Email)
		if _, exists := seen[key]; exists {
			item.Duplicate = true
		} else {
			seen[key] = struct{}{}
		}
		items = append(items, item)
	}
	return items, issues, nil
}

func parseCredentialLine(lineNo int, line string) (Credential, *CredentialIssue) {
	fields := splitCredentialLine(line)
	fail := func(code, detail string) (Credential, *CredentialIssue) {
		return Credential{}, &CredentialIssue{Line: lineNo, Code: code, Detail: detail}
	}
	if len(fields) < 3 {
		return fail("line_invalid_separator", "应为 邮箱、密码、2FA 三个字段，分隔符至少三个连字符")
	}
	email := strings.ToLower(strings.TrimSpace(fields[0]))
	password := fields[1]
	totp := strings.TrimSpace(fields[2])
	if len(email) == 0 || len(email) > 254 || !credEmailPattern.MatchString(email) {
		return fail("email_invalid", "")
	}
	if len(password) == 0 || len(password) > 512 || strings.ContainsAny(password, "\r\n\x00") {
		return fail("password_invalid", "")
	}
	if len(totp) == 0 || len(totp) > 512 || strings.ContainsAny(totp, "\r\n\x00") {
		return fail("totp_invalid", "")
	}
	item := Credential{Line: lineNo, Email: email, Password: password, TOTP: totp}
	if len(fields) >= 4 {
		fourth := strings.TrimSpace(fields[3])
		switch {
		case fourth == "":
		case isHTTPURL(fourth):
			item.MailURL = fourth
		case isAccessTokenLike(fourth):
			item.AccessToken = fourth
		default:
			return fail("fourth_unknown", "第四段必须是 https 链接或 access_token")
		}
	}
	if len(fields) >= 5 {
		fifth := strings.TrimSpace(fields[4])
		switch {
		case fifth == "":
		case isHTTPURL(fifth):
			item.MailURL = fifth
		case len(fifth) <= credMaxToken && !strings.ContainsAny(fifth, "\r\n\x00"):
			item.RefreshToken = fifth
		default:
			return fail("fifth_unknown", "第五段必须是 https 链接或 refresh_token")
		}
	}
	return item, nil
}

func splitCredentialLine(line string) []string {
	// 连续五个及以上连字符时按“三段以上”统一切分，避免把多余连字符带进字段（人类手输常见）。
	if strings.Contains(line, "-----") {
		return credDashPattern.Split(line, 5)
	}
	for _, parts := range [][]string{
		strings.SplitN(line, "----", 5),
		strings.SplitN(line, "---", 5),
		credDashPattern.Split(line, 5),
	} {
		if len(parts) >= 3 {
			return parts
		}
	}
	return strings.SplitN(line, "----", 5)
}

func isHTTPURL(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func isAccessTokenLike(value string) bool {
	if len(value) > credMaxToken || strings.ContainsAny(value, " \t\r\n\x00") {
		return false
	}
	if credJWTLike.MatchString(value) && len(value) > 200 {
		return true
	}
	// 兼容非 JWT 形态的长令牌：长度足够且无空白即视为令牌
	return len(value) >= 200
}

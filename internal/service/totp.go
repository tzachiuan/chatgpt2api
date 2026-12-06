package service

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TOTP（RFC 6238，HMAC-SHA1 / 30 秒 / 6 位），用于邮箱批量导入的 2FA。
// 与 DSH 插件 scripts/auth-worker.py 的 get_totp 行为一致，额外提供 ±1 窗口用于重试。

const totpPeriod = 30

// NormalizeTOTPSecret 归一化 Base32 密钥：去空格与连字符、转大写、补足填充。
func NormalizeTOTPSecret(secret string) (string, error) {
	cleaned := strings.ToUpper(strings.TrimSpace(secret))
	cleaned = strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(cleaned)
	cleaned = strings.TrimRight(cleaned, "=")
	cleaned = strings.TrimSuffix(cleaned, "Z")
	if cleaned == "" {
		return "", errors.New("totp_invalid_base32")
	}
	if remainder := len(cleaned) % 8; remainder != 0 {
		cleaned += strings.Repeat("=", 8-remainder)
	}
	if _, err := base32.StdEncoding.DecodeString(cleaned); err != nil {
		return "", errors.New("totp_invalid_base32")
	}
	return cleaned, nil
}

// TOTPCodeAt 计算指定时刻的 6 位动态码。
func TOTPCodeAt(secret string, at time.Time) (string, error) {
	normalized, err := NormalizeTOTPSecret(secret)
	if err != nil {
		return "", err
	}
	key, err := base32.StdEncoding.DecodeString(normalized)
	if err != nil {
		return "", errors.New("totp_invalid_base32")
	}
	counter := uint64(at.Unix() / totpPeriod)
	var buffer [8]byte
	binary.BigEndian.PutUint64(buffer[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(buffer[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", value%1_000_000), nil
}

// TOTPCandidates 返回上一个 / 当前 / 下一个窗口的动态码，用于 MFA 失败后重试。
func TOTPCandidates(secret string, at time.Time) ([]string, error) {
	if _, err := NormalizeTOTPSecret(secret); err != nil {
		return nil, err
	}
	codes := make([]string, 0, 3)
	for _, offset := range []time.Duration{-totpPeriod * time.Second, 0, totpPeriod * time.Second} {
		code, err := TOTPCodeAt(secret, at.Add(offset))
		if err != nil {
			return nil, err
		}
		if len(codes) == 0 || codes[len(codes)-1] != code {
			codes = append(codes, code)
		}
	}
	return codes, nil
}

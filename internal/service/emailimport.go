package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/basketikun/chatgpt2api/internal/repository"
)

// EmailImportOptions 控制批量导入的节奏与上限。
type EmailImportOptions struct {
	BatchMax          int
	StopAfterFailures int
	Interval          time.Duration
	VaultMax          int
}

// LineResult 是逐行导入结果；邮箱做脱敏，绝不含密码/2FA/。
type LineResult struct {
	Line      int    `json:"line"`
	Email     string `json:"email"`
	OK        bool   `json:"ok"`
	Source    string `json:"source,omitempty"`
	Added     int    `json:"added"`
	Skipped   int    `json:"skipped"`
	Refreshed int    `json:"refreshed"`
	State     string `json:"state,omitempty"`
	Error     string `json:"error,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

// EmailImportService 编排解析、登录、入池与暂存。
type EmailImportService struct {
	accounts *AccountService
	login    *CredLoginService
	vault    *CredentialVault
	repo     *repository.Repository
	options  EmailImportOptions
}

func NewEmailImportService(accounts *AccountService, login *CredLoginService, vault *CredentialVault, repo *repository.Repository, options EmailImportOptions) *EmailImportService {
	return &EmailImportService{accounts: accounts, login: login, vault: vault, repo: repo, options: options}
}

// Import 处理一段文本（成功/失败逐行返回）。
func (s *EmailImportService) Import(ctx context.Context, text string, stopAfter int) (map[string]any, error) {
	items, issues, err := ParseCredentials(text)
	if err != nil {
		return nil, err
	}
	if s.options.BatchMax > 0 && len(items) > s.options.BatchMax {
		return nil, fmt.Errorf("%w：单次最多导入 %d 行", ErrCredentialBatchTooLarge, s.options.BatchMax)
	}
	results := make([]LineResult, 0, len(items)+len(issues))
	for _, issue := range issues {
		results = append(results, LineResult{Line: issue.Line, OK: false, Error: issue.Code, Detail: issue.Detail})
	}
	if stopAfter <= 0 {
		stopAfter = s.options.StopAfterFailures
	}
	consecutiveFailures := 0
	aborted := false
	for index, item := range items {
		if aborted {
			results = append(results, LineResult{Line: item.Line, Email: maskEmail(item.Email), Error: "skipped_after_abort"})
			continue
		}
		if index > 0 && s.options.Interval > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(s.options.Interval):
			}
		}
		result := s.importCredential(ctx, item)
		results = append(results, result)
		if result.OK {
			consecutiveFailures = 0
			continue
		}
		consecutiveFailures++
		if stopAfter > 0 && consecutiveFailures >= stopAfter {
			aborted = true
		}
	}
	return summarizeResults(results), nil
}

// importCredential 处理单条凭据：有效 token 优先，其次密码----2FA登录。
func (s *EmailImportService) importCredential(ctx context.Context, item Credential) LineResult {
	started := time.Now()
	result := LineResult{Line: item.Line, Email: maskEmail(item.Email)}
	defer func() {
		log.Printf("[email-import] line=%d email=%s ok=%v source=%s state=%s error=%s elapsed=%s",
			result.Line, result.Email, result.OK, result.Source, result.State, result.Error, time.Since(started).Round(time.Millisecond))
	}()
	if item.Duplicate {
		result.Error = "duplicate_in_batch"
		return result
	}
	current, err := s.repo.AccountByEmail(ctx, item.Email)
	hasAccount := err == nil
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		result.Error = "database_error"
		result.Detail = err.Error()
		return result
	}
	accountProxy := ""
	deviceID := ""
	if hasAccount {
		accountProxy = current.Proxy
		if current.DeviceID != nil {
			deviceID = *current.DeviceID
		}
	}

	if item.AccessToken != "" {
		expiry := jwtExpiryUnix(item.AccessToken)
		if expiry == 0 || time.Until(time.Unix(expiry, 0)) > 60*time.Second {
			if tokenResult, ok := s.tryAccessToken(ctx, item); ok {
				return tokenResult
			}
		}
	}

	loginResult, loginErr := s.login.Login(ctx, CredLoginInput{
		Email:    item.Email,
		Password: item.Password,
		TOTP:     item.TOTP,
		DeviceID: deviceID,
		Proxy:    accountProxy,
	})
	if loginErr != nil {
		code, detail := loginErrorParts(loginErr)
		result.Error = code
		result.Detail = detail
		result.State = vaultStateFailed
		if _, upsertErr := s.vault.Upsert(item, vaultStateFailed, code, s.options.VaultMax); upsertErr != nil {
			result.Detail = strings.TrimSpace(detail + " 暂存失败:" + upsertErr.Error())
		}
		return result
	}

	deviceValue, sessionValue := loginResult.DeviceID, loginResult.SessionID
	profileValue := loginResult.ProfileName
	account := repository.Account{
		AccessToken:  loginResult.AccessToken,
		RefreshToken: loginResult.RefreshToken,
		IDToken:      loginResult.IDToken,
		DeviceID:     &deviceValue,
		SessionID:    &sessionValue,
	}
	if profileValue != "" {
		account.FPProfile = &profileValue
	}
	added, skipped, refreshed, failures, addErr := s.accounts.Add(ctx, []repository.Account{account})
	if addErr != nil {
		result.Error = "add_failed"
		result.Detail = addErr.Error()
		return result
	}
	result.OK = true
	result.Source = "login"
	result.Added = added
	result.Skipped = skipped
	result.Refreshed = refreshed
	result.State = "added"
	if len(failures) > 0 {
		result.Detail = "额度刷新失败，稍后自动重试"
	}
	_, _ = s.vault.DeleteByEmail(item.Email)
	return result
}

// tryAccessToken 直接复用已有 access_token 入池；令牌被上游拒绝时返回 false 以走登录。
func (s *EmailImportService) tryAccessToken(ctx context.Context, item Credential) (LineResult, bool) {
	result := LineResult{Line: item.Line, Email: maskEmail(item.Email), Source: "cached_token"}
	added, skipped, refreshed, failures, err := s.accounts.Add(ctx, []repository.Account{{AccessToken: item.AccessToken}})
	if err != nil {
		return result, false
	}
	if tokenRejected(failures) {
		return result, false
	}
	result.OK = true
	result.Added = added
	result.Skipped = skipped
	result.Refreshed = refreshed
	result.State = "added"
	if len(failures) > 0 {
		result.Detail = "额度刷新失败，稍后自动重试"
	}
	_, _ = s.vault.DeleteByEmail(item.Email)
	return result, true
}

// Stage 只把凭据写入加密暂存库，不做登录。
func (s *EmailImportService) Stage(text string) (map[string]any, error) {
	items, issues, err := ParseCredentials(text)
	if err != nil {
		return nil, err
	}
	if s.options.BatchMax > 0 && len(items) > s.options.BatchMax {
		return nil, fmt.Errorf("%w：单次最多导入 %d 行", ErrCredentialBatchTooLarge, s.options.BatchMax)
	}
	added, skipped, stageErr := s.vault.Stage(items, s.options.VaultMax)
	count, _ := s.vault.Count()
	response := map[string]any{"added": added, "skipped": skipped, "invalid": len(issues), "errors": issues, "count": count}
	if stageErr != nil {
		return response, stageErr
	}
	return response, nil
}

// Pending 返回待授权列表（不含密码----2FA）。
func (s *EmailImportService) Pending() (map[string]any, error) {
	records, err := s.vault.All()
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(records))
	for _, record := range records {
		items = append(items, map[string]any{
			"id":        record.ID,
			"email":     maskEmail(record.Email),
			"createdAt": record.CreatedAt,
			"state":     record.State,
			"lastError": record.LastError,
		})
	}
	return map[string]any{"count": len(items), "items": items}, nil
}

// Authorize 对暂存记录触发登录（单条或全部）。
func (s *EmailImportService) Authorize(ctx context.Context, id string, all bool) (map[string]any, error) {
	records, err := s.vault.All()
	if err != nil {
		return nil, err
	}
	if !all {
		if strings.TrimSpace(id) == "" {
			return nil, errors.New("缺少待授权账号 ID")
		}
		filtered := make([]VaultRecord, 0, 1)
		for _, record := range records {
			if record.ID == id {
				filtered = append(filtered, record)
			}
		}
		if len(filtered) == 0 {
			return nil, errors.New("待授权账号不存在")
		}
		records = filtered
	}
	if len(records) == 0 {
		return nil, errors.New("没有待授权的暂存账号")
	}
	if s.options.BatchMax > 0 && len(records) > s.options.BatchMax {
		records = records[:s.options.BatchMax]
	}
	results := make([]LineResult, 0, len(records))
	for index, record := range records {
		if index > 0 && s.options.Interval > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(s.options.Interval):
			}
		}
		results = append(results, s.importCredential(ctx, Credential{
			Line:         index + 1,
			Email:        record.Email,
			Password:     record.Password,
			TOTP:         record.TOTP,
			MailURL:      record.MailURL,
			AccessToken:  record.AccessToken,
			RefreshToken: record.RefreshToken,
		}))
	}
	return summarizeResults(results), nil
}

// Vault 暴露给 handler 做单条删除。
func (s *EmailImportService) Vault() *CredentialVault { return s.vault }

// summarizeResults 按行号排序并汇总成功/失败数。
func summarizeResults(results []LineResult) map[string]any {
	sort.SliceStable(results, func(i, j int) bool { return results[i].Line < results[j].Line })
	success, failed := 0, 0
	for _, result := range results {
		if result.OK {
			success++
		} else {
			failed++
		}
	}
	return map[string]any{"total": len(results), "success": success, "failed": failed, "results": results}
}

func loginErrorParts(err error) (string, string) {
	var loginErr *LoginError
	if errors.As(err, &loginErr) {
		return loginErr.Code, loginErr.Detail
	}
	return "login_failed", err.Error()
}

func tokenRejected(failures []map[string]string) bool {
	for _, failure := range failures {
		message := strings.ToLower(failure["error"])
		for _, marker := range []string{"401", "invalid_grant", "invalid_token", "expired"} {
			if strings.Contains(message, marker) {
				return true
			}
		}
	}
	return false
}

func jwtExpiryUnix(token string) int64 {
	claims := tokenClaims(token)
	value, ok := claims["exp"].(float64)
	if !ok {
		return 0
	}
	return int64(value)
}

func maskEmail(email string) string {
	at := strings.Index(email, "@")
	if at <= 0 {
		return "***"
	}
	local := email[:at]
	if len(local) <= 1 {
		return "***" + email[at:]
	}
	return local[:1] + "***" + email[at:]
}

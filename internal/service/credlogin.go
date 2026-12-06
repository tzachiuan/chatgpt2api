package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"net/url"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"github.com/google/uuid"
)

// 邮箱 + 密码----2FA 登录换 Token。
// 流程与 DSH 插件 scripts/auth-worker.py 对齐：PKCE → sentinel PoW → password/verify
// →（需要时）mfa/verify → oauth/token。

// LoginError 携带稳定的错误码，便于逐行结果与前端展示。
type LoginError struct {
	Code   string
	Detail string
}

func (e *LoginError) Error() string { return e.Code }

func loginError(code, detail string) *LoginError {
	if len(detail) > 300 {
		detail = detail[:300]
	}
	return &LoginError{Code: code, Detail: detail}
}

type loginProfileChoice struct {
	Name    string
	Version string
	Profile profiles.ClientProfile
}

// loginProfileChoices 是登录可用的 Chrome 指纹档位。
// 默认统一使用 chrome_146（与插件 token 交换客户端同一版本）；P2 开关打开时按账号固定分配。
var loginProfileChoices = []loginProfileChoice{
	{Name: "chrome_110", Version: "110.0.0.0", Profile: profiles.Chrome_110},
	{Name: "chrome_120", Version: "120.0.0.0", Profile: profiles.Chrome_120},
	{Name: "chrome_133", Version: "133.0.0.0", Profile: profiles.Chrome_133},
	{Name: "chrome_146", Version: "146.0.0.0", Profile: profiles.Chrome_146},
}

func loginProfileFor(email string, perAccount bool) loginProfileChoice {
	if perAccount && email != "" {
		index := int(crc32.ChecksumIEEE([]byte(strings.ToLower(email)))) % len(loginProfileChoices)
		return loginProfileChoices[index]
	}
	return loginProfileChoices[len(loginProfileChoices)-1]
}

// CredLoginInput 是一次登录所需的全部输入。
type CredLoginInput struct {
	Email    string
	Password string
	TOTP     string
	DeviceID string
	Proxy    string
}

// CredLoginResult 是登录成功后拿到的令牌与指纹信息。
type CredLoginResult struct {
	AccessToken  string
	RefreshToken string
	IDToken      string
	DeviceID     string
	SessionID    string
	ProfileName  string
	ExpiresIn    int64
}

// CredLoginService 负责密码 + TOTP 登录。
type CredLoginService struct {
	proxy             *ProxyService
	perAccountProfile bool
}

func NewCredLoginService(proxy *ProxyService, perAccountProfile bool) *CredLoginService {
	return &CredLoginService{proxy: proxy, perAccountProfile: perAccountProfile}
}

type authPagePayload struct {
	Type    string `json:"type"`
	Payload struct {
		FactorID string `json:"factor_id"`
		Factors  []struct {
			ID string `json:"id"`
		} `json:"factors"`
	} `json:"payload"`
}

type authResponse struct {
	ContinueURL string          `json:"continue_url"`
	Page        authPagePayload `json:"page"`
	Error       struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

// Login 执行完整登录流程。
func (s *CredLoginService) Login(ctx context.Context, in CredLoginInput) (CredLoginResult, error) {
	spec := loginProfileFor(in.Email, s.perAccountProfile)
	client, err := s.proxy.LoginTLSClient(in.Proxy, spec.Profile, 90)
	if err != nil {
		return CredLoginResult{}, loginError("network", err.Error())
	}
	deviceID := strings.TrimSpace(in.DeviceID)
	if deviceID == "" {
		deviceID = uuid.NewString()
	}
	sessionID := uuid.NewString()
	userAgent := chromeUserAgent(spec.Version)
	setAuthCookies(client, deviceID)

	verifier := randomURLSafe(64)
	challengeHash := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(challengeHash[:])
	params := url.Values{
		"issuer":                {openAIAuthBase},
		"client_id":             {openAIPlatformClientID},
		"audience":              {openAIAudience},
		"redirect_uri":          {openAIRedirectURI},
		"device_id":             {deviceID},
		"screen_hint":           {"login_or_signup"},
		"max_age":               {"0"},
		"login_hint":            {in.Email},
		"scope":                 {"openid profile email offline_access"},
		"response_type":         {"code"},
		"response_mode":         {"query"},
		"state":                 {randomURLSafe(32)},
		"nonce":                 {randomURLSafe(32)},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"auth0Client":           {openAIAuth0Client},
	}
	authorizeURL := openAIAuthBase + "/api/accounts/authorize?" + params.Encode()
	response, _, err := doFollow(client, fhttp.MethodGet, authorizeURL, nil, chromeHeaders(spec.Version, deviceID), 8)
	if err != nil {
		return CredLoginResult{}, loginError("network", err.Error())
	}
	if response.StatusCode != 200 && response.StatusCode != 302 {
		return CredLoginResult{}, loginError(fmt.Sprintf("authorize_failed_%d", response.StatusCode), "")
	}

	sentinelState := "ok"
	passwordHeaders := loginHeaders(spec.Version, deviceID)
	passwordHeaders["referer"] = openAIAuthBase + "/email-verification"
	if token, sc, sentinelErr := buildSentinelToken(client, deviceID, "password_verify", userAgent); sentinelErr == nil {
		passwordHeaders["openai-sentinel-token"] = token
		if sc != "" {
			setSentinelCookie(client, sc)
		}
	} else {
		sentinelState = "failed:" + sentinelErr.Error()
	}
	body, _ := json.Marshal(map[string]string{"password": in.Password})
	response, payload, err := doRequest(client, fhttp.MethodPost, openAIAuthBase+"/api/accounts/password/verify", body, passwordHeaders)
	if err != nil {
		return CredLoginResult{}, loginError("network", err.Error())
	}
	var decoded authResponse
	json.Unmarshal(payload, &decoded)
	log.Printf("[cred-login] profile=%s device=%s sentinel=%s password_verify=%d page=%s",
		spec.Name, shortDeviceID(deviceID), sentinelState, response.StatusCode, decoded.Page.Type)
	if response.StatusCode != 200 {
		return CredLoginResult{}, mapAuthError(response.StatusCode, decoded, payload)
	}

	code := codeFromContinueURL(decoded.ContinueURL)
	mfaUsed := false
	if code == "" && decoded.Page.Type == "mfa_challenge" {
		mfaUsed = true
		factorID := decoded.Page.Payload.FactorID
		if factorID == "" && len(decoded.Page.Payload.Factors) > 0 {
			factorID = decoded.Page.Payload.Factors[0].ID
		}
		if factorID == "" {
			return CredLoginResult{}, loginError("mfa_challenge_no_factor_id", snippet(payload))
		}
		if strings.TrimSpace(in.TOTP) == "" {
			return CredLoginResult{}, loginError("mfa_requires_totp", "")
		}
		codes, totpErr := TOTPCandidates(in.TOTP, time.Now())
		if totpErr != nil {
			return CredLoginResult{}, loginError("totp_invalid_base32", "")
		}
		var lastStatus int
		for _, totpCode := range codes {
			headers := loginHeaders(spec.Version, deviceID)
			headers["referer"] = openAIAuthBase + "/mfa-challenge/" + factorID
			if token, sc, sentinelErr := buildSentinelToken(client, deviceID, "verify_mfa", userAgent); sentinelErr == nil {
				headers["openai-sentinel-token"] = token
				if sc != "" {
					setSentinelCookie(client, sc)
				}
			}
			mfaBody, _ := json.Marshal(map[string]string{"id": factorID, "type": "totp", "code": totpCode})
			response, payload, err = doRequest(client, fhttp.MethodPost, openAIAuthBase+"/api/accounts/mfa/verify", mfaBody, headers)
			if err != nil {
				return CredLoginResult{}, loginError("network", err.Error())
			}
			lastStatus = response.StatusCode
			if response.StatusCode != 200 {
				continue
			}
			var mfaResponse authResponse
			json.Unmarshal(payload, &mfaResponse)
			code = codeFromContinueURL(mfaResponse.ContinueURL)
			break
		}
		if code == "" {
			return CredLoginResult{}, loginError(fmt.Sprintf("mfa_verify_failed_%d", lastStatus), snippet(payload))
		}
	}
	if code == "" {
		return CredLoginResult{}, loginError("no_auth_code_obtained", snippet(payload))
	}

	exchangeBody, _ := json.Marshal(map[string]string{
		"client_id":     openAIPlatformClientID,
		"code_verifier": verifier,
		"grant_type":    "authorization_code",
		"code":          code,
		"redirect_uri":  openAIRedirectURI,
	})
	log.Printf("[cred-login] profile=%s device=%s mfa=%v code=obtained", spec.Name, shortDeviceID(deviceID), mfaUsed)
	response, payload, err = doRequest(client, fhttp.MethodPost, openAIAuthBase+"/api/accounts/oauth/token", exchangeBody, tokenHeaders(spec.Version))
	if err != nil {
		return CredLoginResult{}, loginError("network", err.Error())
	}
	var tokens tokenResponse
	json.Unmarshal(payload, &tokens)
	if response.StatusCode != 200 {
		return CredLoginResult{}, loginError(fmt.Sprintf("token_exchange_failed_%d", response.StatusCode), snippet(payload))
	}
	accessToken := strings.TrimSpace(tokens.AccessToken)
	if accessToken == "" {
		return CredLoginResult{}, loginError("empty_access_token", snippet(payload))
	}
	return CredLoginResult{
		AccessToken:  accessToken,
		RefreshToken: strings.TrimSpace(tokens.RefreshToken),
		IDToken:      strings.TrimSpace(tokens.IDToken),
		DeviceID:     deviceID,
		SessionID:    sessionID,
		ProfileName:  spec.Name,
		ExpiresIn:    tokens.ExpiresIn,
	}, nil
}

func shortDeviceID(deviceID string) string {
	if len(deviceID) <= 8 {
		return deviceID
	}
	return deviceID[:8]
}

func mapAuthError(status int, decoded authResponse, payload []byte) error {
	message := decoded.Error.Message
	code := decoded.Error.Code
	lower := strings.ToLower(message)
	switch {
	case code == "unsupported_country_region_territory":
		return loginError("unsupported_country_region_territory", message)
	case code == "invalid_state":
		return loginError("invalid_state", message)
	case strings.Contains(lower, "invalid") && (strings.Contains(lower, "credential") || strings.Contains(lower, "password")):
		return loginError("invalid_password", message)
	case status == 401 || status == 403:
		return loginError(fmt.Sprintf("password_verify_failed_%d", status), snippet(payload))
	default:
		return loginError(fmt.Sprintf("password_verify_failed_%d", status), snippet(payload))
	}
}

func codeFromContinueURL(continueURL string) string {
	if continueURL == "" || !strings.Contains(continueURL, "code=") {
		return ""
	}
	parsed, err := url.Parse(continueURL)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Query().Get("code"))
}

func snippet(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	text := string(payload)
	if strings.Contains(text, "<html") || strings.Contains(text, "<!DOCTYPE") {
		return "html_response"
	}
	if len(text) > 300 {
		return text[:300]
	}
	return text
}

func chromeUserAgent(version string) string {
	if version == "" {
		version = "146.0.0.0"
	}
	return "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + version + " Safari/537.36"
}

func chromeSecChUA(version string) string {
	major := version
	if index := strings.Index(version, "."); index > 0 {
		major = version[:index]
	}
	return `"Chromium";v="` + major + `", "Google Chrome";v="` + major + `", "Not/A)Brand";v="99"`
}

func chromeHeaders(version, deviceID string) map[string]string {
	return map[string]string{
		"accept":                    "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8",
		"accept-language":           "zh-CN,zh;q=0.9",
		"user-agent":                chromeUserAgent(version),
		"sec-ch-ua":                 chromeSecChUA(version),
		"sec-ch-ua-mobile":          "?0",
		"sec-ch-ua-platform":        `"Windows"`,
		"sec-fetch-dest":            "document",
		"sec-fetch-mode":            "navigate",
		"sec-fetch-site":            "none",
		"upgrade-insecure-requests": "1",
		"oai-device-id":             deviceID,
	}
}

func loginHeaders(version, deviceID string) map[string]string {
	return map[string]string{
		"accept":             "application/json",
		"accept-language":    "zh-CN,zh;q=0.9",
		"content-type":       "application/json",
		"origin":             openAIAuthBase,
		"priority":           "u=1, i",
		"user-agent":         chromeUserAgent(version),
		"sec-ch-ua":          chromeSecChUA(version),
		"sec-ch-ua-mobile":   "?0",
		"sec-ch-ua-platform": `"Windows"`,
		"sec-fetch-dest":     "empty",
		"sec-fetch-mode":     "cors",
		"sec-fetch-site":     "same-origin",
		"oai-device-id":      deviceID,
	}
}

func tokenHeaders(version string) map[string]string {
	return map[string]string{
		"accept":             "*/*",
		"accept-language":    "zh-CN,zh;q=0.9",
		"auth0-client":       openAIAuth0Client,
		"cache-control":      "no-cache",
		"content-type":       "application/json",
		"origin":             openAIPlatformBase,
		"pragma":             "no-cache",
		"priority":           "u=1, i",
		"referer":            openAIPlatformBase + "/",
		"user-agent":         chromeUserAgent(version),
		"sec-ch-ua":          chromeSecChUA(version),
		"sec-ch-ua-mobile":   "?0",
		"sec-ch-ua-platform": `"Windows"`,
		"sec-fetch-dest":     "empty",
		"sec-fetch-mode":     "cors",
		"sec-fetch-site":     "same-site",
	}
}

func setAuthCookies(client tls_client.HttpClient, deviceID string) {
	authURL, err := url.Parse(openAIAuthBase)
	if err != nil {
		return
	}
	cookies := []*fhttp.Cookie{
		{Name: "oai-did", Value: deviceID, Domain: ".auth.openai.com", Path: "/"},
		{Name: "oai-did", Value: deviceID, Domain: "auth.openai.com", Path: "/"},
	}
	client.SetCookies(authURL, cookies)
}

func setSentinelCookie(client tls_client.HttpClient, value string) {
	rootURL, err := url.Parse("https://openai.com")
	if err != nil {
		return
	}
	client.SetCookies(rootURL, []*fhttp.Cookie{{Name: "oai-sc", Value: value, Domain: ".openai.com", Path: "/", Secure: true}})
}

func doRequest(client httpDoer, method, target string, body []byte, headers map[string]string) (*fhttp.Response, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := fhttp.NewRequest(method, target, reader)
	if err != nil {
		return nil, nil, err
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	payload, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if readErr != nil {
		return response, nil, readErr
	}
	return response, payload, nil
}

func doFollow(client httpDoer, method, target string, body []byte, headers map[string]string, maxHops int) (*fhttp.Response, []byte, error) {
	current := target
	currentMethod := method
	currentBody := body
	for hop := 0; hop < maxHops; hop++ {
		response, payload, err := doRequest(client, currentMethod, current, currentBody, headers)
		if err != nil {
			return nil, nil, err
		}
		if response.StatusCode < 300 || response.StatusCode >= 400 {
			return response, payload, nil
		}
		location := response.Header.Get("Location")
		if location == "" {
			return response, payload, nil
		}
		next, err := resolveReference(current, location)
		if err != nil {
			return response, payload, nil
		}
		current = next
		currentMethod = fhttp.MethodGet
		currentBody = nil
	}
	return nil, nil, errors.New("too_many_redirects")
}

func resolveReference(base, reference string) (string, error) {
	baseURL, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	refURL, err := url.Parse(reference)
	if err != nil {
		return "", err
	}
	return baseURL.ResolveReference(refURL).String(), nil
}

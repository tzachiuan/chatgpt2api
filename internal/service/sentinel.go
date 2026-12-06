package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

// Sentinel PoW 令牌生成，逐项对齐 DSH 插件 utils/sentinel.py：
// 先向 sentinel.openai.com 取 challenge token，再用 FNV-1a-32 + base64 配置数组做工作量证明。

const (
	sentinelRequestURL   = "https://sentinel.openai.com/backend-api/sentinel/req"
	sentinelScriptSource = "https://sentinel.openai.com/sentinel/20260124ceb8/sdk.js"
	sentinelMaxAttempts  = 500_000
	sentinelErrorPrefix  = "wQ8Lk5FbGpA2NcR9dShT6gYjU7VxZ4D"
	sentinelUserAgent    = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
	sentinelSecChUA      = `"Chromium";v="146", "Google Chrome";v="146", "Not/A)Brand";v="99"`
)

// httpDoer 由 bogdanfinn/tls-client 的客户端满足。
type httpDoer interface {
	Do(req *fhttp.Request) (*fhttp.Response, error)
}

type sentinelGenerator struct {
	deviceID string
	agent    string
	sid      string
	rnd      *rand.Rand
}

func newSentinelGenerator(deviceID, userAgent string) *sentinelGenerator {
	if userAgent == "" {
		userAgent = sentinelUserAgent
	}
	return &sentinelGenerator{
		deviceID: deviceID,
		agent:    userAgent,
		sid:      uuid.NewString(),
		rnd:      rand.New(rand.NewSource(time.Now().UnixNano())),
	}
}

func (g *sentinelGenerator) fnv1a32(text string) string {
	var h uint32 = 2166136261
	for _, ch := range text {
		h ^= uint32(ch)
		h *= 16777619
	}
	h ^= h >> 16
	h *= 2246822507
	h ^= h >> 13
	h *= 3266489909
	h ^= h >> 16
	return fmt.Sprintf("%08x", h)
}

func (g *sentinelGenerator) config() []any {
	perfNow := 1000 + g.rnd.Float64()*49000
	pick := func(values []string) string { return values[g.rnd.Intn(len(values))] }
	return []any{
		"1920x1080",
		time.Now().UTC().Format("Mon Jan 02 2006 15:04:05") + " GMT+0000 (Coordinated Universal Time)",
		4294705152,
		g.rnd.Float64(),
		g.agent,
		sentinelScriptSource,
		nil,
		nil,
		"en-US",
		g.rnd.Float64(),
		pick([]string{"vendorSub-undefined", "plugins-undefined", "mimeTypes-undefined", "hardwareConcurrency-undefined"}),
		pick([]string{"location", "implementation", "URL", "documentURI", "compatMode"}),
		pick([]string{"Object", "Function", "Array", "Number", "parseFloat", "undefined"}),
		perfNow,
		g.sid,
		"",
		[]int{4, 8, 12, 16}[g.rnd.Intn(4)],
		float64(time.Now().UnixMilli()) - perfNow,
	}
}

func encodeSentinelJSON(value any) string {
	buffer := &bytes.Buffer{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return ""
	}
	raw := strings.TrimRight(buffer.String(), "\n")
	return base64.StdEncoding.EncodeToString([]byte(raw))
}

func (g *sentinelGenerator) requirementsToken() string {
	data := g.config()
	data[3] = 1
	data[9] = 5 + g.rnd.Intn(46)
	return "gAAAAAC" + encodeSentinelJSON(data)
}

func (g *sentinelGenerator) token(seed, difficulty string) string {
	start := time.Now()
	data := g.config()
	if difficulty == "" {
		difficulty = "0"
	}
	for attempt := 0; attempt < sentinelMaxAttempts; attempt++ {
		data[3] = attempt
		data[9] = float64(time.Since(start).Milliseconds())
		payload := encodeSentinelJSON(data)
		hash := g.fnv1a32(seed + payload)
		if len(hash) >= len(difficulty) && hash[:len(difficulty)] <= difficulty {
			return "gAAAAAB" + payload + "~S"
		}
	}
	return "gAAAAAB" + sentinelErrorPrefix + encodeSentinelJSON("None")
}

// buildSentinelToken 返回 (openai-sentinel-token 头值, oai-sc cookie 值)。
func buildSentinelToken(client httpDoer, deviceID, flow, userAgent string) (string, string, error) {
	if client == nil {
		return "", "", errors.New("sentinel_client_missing")
	}
	generator := newSentinelGenerator(deviceID, userAgent)
	payload := map[string]any{"p": generator.requirementsToken(), "id": deviceID, "flow": flow}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", "", err
	}
	request, err := fhttp.NewRequest(fhttp.MethodPost, sentinelRequestURL, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	request.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	request.Header.Set("Referer", "https://sentinel.openai.com/backend-api/sentinel/frame.html")
	request.Header.Set("Origin", "https://sentinel.openai.com")
	request.Header.Set("User-Agent", generator.agent)
	request.Header.Set("sec-ch-ua", sentinelSecChUA)
	request.Header.Set("sec-ch-ua-mobile", "?0")
	request.Header.Set("sec-ch-ua-platform", `"Windows"`)
	response, err := client.Do(request)
	if err != nil {
		return "", "", fmt.Errorf("sentinel_request_failed: %w", err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", "", err
	}
	var decoded struct {
		Token       string `json:"token"`
		ProofOfWork struct {
			Required   bool   `json:"required"`
			Seed       string `json:"seed"`
			Difficulty string `json:"difficulty"`
		} `json:"proofofwork"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &decoded) != nil {
		// 与插件一致：解析失败时降级为 requirements token，不阻断登录
		fallback, _ := json.Marshal(map[string]any{"p": generator.requirementsToken(), "t": "", "c": "", "id": deviceID, "flow": flow})
		return string(fallback), "", nil
	}
	token := strings.TrimSpace(decoded.Token)
	if response.StatusCode != 200 || token == "" {
		return "", "", fmt.Errorf("sentinel_req_failed_%d", response.StatusCode)
	}
	pValue := generator.requirementsToken()
	if decoded.ProofOfWork.Required && decoded.ProofOfWork.Seed != "" {
		pValue = generator.token(decoded.ProofOfWork.Seed, decoded.ProofOfWork.Difficulty)
	}
	value, err := json.Marshal(map[string]string{
		"p":    pValue,
		"t":    "",
		"c":    token,
		"id":   deviceID,
		"flow": flow,
	})
	if err != nil {
		return "", "", err
	}
	return string(value), "0" + token, nil
}

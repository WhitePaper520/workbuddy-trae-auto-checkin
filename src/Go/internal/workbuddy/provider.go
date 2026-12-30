package workbuddy

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"checkinpulse/internal/core"
)

const (
	DefaultBaseURL     = "https://www.codebuddy.cn"
	DefaultAuthBaseURL = "https://copilot.tencent.com"
	DefaultUA          = "CLI/2.63.2 CodeBuddy/2.63.2"
	refreshMargin      = 24 * time.Hour
	creditPageSize     = 100
	creditMaxPages     = 100
)

var deadMarkers = []string{"Offline user session not found", "12153"}

// Provider 实现 WorkBuddy（腾讯 CodeBuddy 国内版）的登录、续期、签到与积分查询。
type Provider struct {
	BaseURL      string
	AuthBaseURL  string
	UserAgent    string
	HTTPClient   *http.Client
	PollInterval time.Duration
	OpenBrowser  func(url string) error
	Now          func() time.Time
}

// NewProvider 创建默认配置的 WorkBuddy Provider。
func NewProvider() *Provider {
	return &Provider{
		BaseURL:      DefaultBaseURL,
		AuthBaseURL:  DefaultAuthBaseURL,
		UserAgent:    DefaultUA,
		HTTPClient:   &http.Client{Timeout: 30 * time.Second},
		PollInterval: 5 * time.Second,
		OpenBrowser:  openSystemBrowser,
		Now:          time.Now,
	}
}

func (p *Provider) Platform() core.Platform { return core.PlatformWorkBuddy }

func (p *Provider) baseURL() string {
	if p.BaseURL == "" {
		return DefaultBaseURL
	}
	return strings.TrimRight(p.BaseURL, "/")
}

func (p *Provider) authBaseURL() string {
	if p.AuthBaseURL == "" {
		return DefaultAuthBaseURL
	}
	return strings.TrimRight(p.AuthBaseURL, "/")
}

func (p *Provider) userAgent() string {
	if p.UserAgent == "" {
		return DefaultUA
	}
	return p.UserAgent
}

func (p *Provider) client() *http.Client {
	if p.HTTPClient == nil {
		return &http.Client{Timeout: 30 * time.Second}
	}
	return p.HTTPClient
}

func (p *Provider) now() time.Time {
	if p.Now == nil {
		return time.Now()
	}
	return p.Now()
}

func (p *Provider) pollInterval() time.Duration {
	if p.PollInterval <= 0 {
		return 5 * time.Second
	}
	return p.PollInterval
}

func openSystemBrowser(target string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
	case "darwin":
		return exec.Command("open", target).Start()
	default:
		return exec.Command("xdg-open", target).Start()
	}
}

func (p *Provider) doJSON(ctx context.Context, method, fullURL string, headers map[string]string, body any) (map[string]any, int, error) {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := p.client().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("网络请求失败: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("读取响应失败: %w", err)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{"_status": resp.StatusCode}, resp.StatusCode, nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{"_raw": string(raw), "_status": resp.StatusCode}, resp.StatusCode, nil
	}
	return out, resp.StatusCode, nil
}

func (p *Provider) authHeaders(accessToken string) map[string]string {
	return map[string]string{
		"User-Agent":    p.userAgent(),
		"Authorization": "Bearer " + accessToken, // 实测必须携带 Bearer 前缀
		"Content-Type":  "application/json",
	}
}

// LoginOAuth 通过 WorkBuddy OAuth 设备授权流程获取登录凭证。
func (p *Provider) LoginOAuth(ctx context.Context, opts core.OAuthOptions) (core.SecretToken, error) {
	resp, _, err := p.doJSON(
		ctx,
		http.MethodPost,
		p.authBaseURL()+"/v2/plugin/auth/state?platform=CLI",
		map[string]string{"User-Agent": p.userAgent(), "Content-Type": "application/json"},
		map[string]any{},
	)
	if err != nil {
		return core.SecretToken{}, err
	}
	data := asMap(resp["data"])
	state := asString(data["state"])
	authURL := asString(data["authUrl"])
	if state == "" || authURL == "" {
		return core.SecretToken{}, fmt.Errorf("无法获取授权 state: %s", truncateJSON(resp, 200))
	}
	if opts.OnAuthURL != nil {
		opts.OnAuthURL(authURL)
	}
	if p.OpenBrowser != nil {
		_ = p.OpenBrowser(authURL)
	}

	pollURL := p.authBaseURL() + "/v2/plugin/auth/token?state=" + url.QueryEscape(state)
	ticker := time.NewTicker(p.pollInterval())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return core.SecretToken{}, errors.New("登录已取消或超时，请重试")
		case <-ticker.C:
			tokResp, _, err := p.doJSON(ctx, http.MethodGet, pollURL, map[string]string{"User-Agent": p.userAgent()}, nil)
			if err != nil {
				continue
			}
			td := asMap(tokResp["data"])
			access := firstNonEmpty(asString(td["accessToken"]), asString(td["access_token"]))
			if access == "" {
				continue
			}
			refresh := firstNonEmpty(asString(td["refreshToken"]), asString(td["refresh_token"]))
			expiresIn := asFloat(td["expiresIn"])
			if expiresIn <= 0 {
				expiresIn = asFloat(td["expires_in"])
			}
			if expiresIn <= 0 {
				expiresIn = 7 * 24 * 3600
			}
			domain := firstNonEmpty(asString(td["domain"]), "codebuddy.cn")
			uid := extractUIDFromJWT(access)
			if uid == "" {
				uid = "workbuddy"
			}
			return core.SecretToken{
				AccessToken:  access,
				RefreshToken: refresh,
				ExpiresAt:    p.now().Add(time.Duration(expiresIn) * time.Second).Unix(),
				UID:          uid,
				Domain:       domain,
			}, nil
		}
	}
}

// ValidateToken 校验手动导入的 Token（必要时自动尝试用 RefreshToken 换新）。
func (p *Provider) ValidateToken(ctx context.Context, tok core.SecretToken) (core.SecretToken, error) {
	if tok.AccessToken == "" && tok.RefreshToken != "" {
		refreshed, rejected, err := p.RefreshToken(ctx, tok)
		if err != nil {
			if rejected {
				return tok, core.ErrAuthExpired
			}
			return tok, err
		}
		tok = refreshed
	}
	if tok.AccessToken == "" {
		return tok, errors.New("缺少有效的 AccessToken")
	}
	if tok.UID == "" {
		tok.UID = extractUIDFromJWT(tok.AccessToken)
	}
	if tok.Domain == "" {
		tok.Domain = "codebuddy.cn"
	}

	st, statusCode, err := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/v2/billing/meter/checkin-activity-status", p.authHeaders(tok.AccessToken), map[string]any{})
	if err != nil {
		return tok, err
	}
	if statusCode == http.StatusUnauthorized || isDeadSession(st) {
		if tok.RefreshToken != "" {
			refreshed, rejected, rErr := p.RefreshToken(ctx, tok)
			if rErr == nil {
				return refreshed, nil
			}
			if rejected {
				return tok, core.ErrAuthExpired
			}
			return tok, rErr
		}
		return tok, core.ErrAuthExpired
	}
	return tok, nil
}

// RefreshToken 用 RefreshToken 换取新的 AccessToken。
func (p *Provider) RefreshToken(ctx context.Context, tok core.SecretToken) (core.SecretToken, bool, error) {
	if tok.RefreshToken == "" {
		return tok, true, core.ErrAuthExpired
	}
	resp, statusCode, err := p.doJSON(
		ctx,
		http.MethodPost,
		p.authBaseURL()+"/v2/plugin/auth/token/refresh",
		map[string]string{"User-Agent": p.userAgent(), "Content-Type": "application/json"},
		map[string]any{"refreshToken": tok.RefreshToken},
	)
	if err != nil {
		return tok, false, err
	}
	data := asMap(resp["data"])
	newAccess := firstNonEmpty(asString(data["accessToken"]), asString(data["access_token"]))
	if newAccess == "" {
		rejected := statusCode == http.StatusUnauthorized || isDeadSession(resp) || asInt(resp["code"]) != 0
		return tok, rejected, fmt.Errorf("刷新 Token 失败: %s", truncateJSON(resp, 160))
	}
	newRefresh := firstNonEmpty(asString(data["refreshToken"]), asString(data["refresh_token"]), tok.RefreshToken)
	expiresIn := asFloat(data["expiresIn"])
	if expiresIn <= 0 {
		expiresIn = asFloat(data["expires_in"])
	}
	if expiresIn <= 0 {
		expiresIn = 7 * 24 * 3600
	}
	tok.AccessToken = newAccess
	tok.RefreshToken = newRefresh
	tok.ExpiresAt = p.now().Add(time.Duration(expiresIn) * time.Second).Unix()
	if tok.UID == "" {
		tok.UID = extractUIDFromJWT(newAccess)
	}
	return tok, false, nil
}

func (p *Provider) needsRefresh(tok core.SecretToken) bool {
	if tok.ExpiresAt <= 0 {
		return false
	}
	return time.Unix(tok.ExpiresAt, 0).Sub(p.now()) < refreshMargin
}

// Checkin 执行 WorkBuddy 每日签到并回读当前总积分。
func (p *Provider) Checkin(ctx context.Context, tok core.SecretToken) (core.CheckinOutcome, error) {
	outcome := core.CheckinOutcome{}

	if p.needsRefresh(tok) {
		refreshed, rejected, err := p.RefreshToken(ctx, tok)
		if err != nil {
			if rejected {
				outcome.Status = core.StatusAuthExpired
				outcome.AuthExpired = true
				outcome.Message = "Token 失效且刷新失败，请重新登录"
				return outcome, core.ErrAuthExpired
			}
		} else {
			tok = refreshed
			outcome.TokenUpdated = true
			outcome.UpdatedToken = tok
		}
	}

	st, statusCode, err := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/v2/billing/meter/checkin-activity-status", p.authHeaders(tok.AccessToken), map[string]any{})
	if err != nil {
		outcome.Status = core.StatusError
		outcome.Message = "查询状态失败: " + err.Error()
		return outcome, err
	}
	if statusCode == http.StatusUnauthorized || isDeadSession(st) {
		// 尝试刷新一次
		if tok.RefreshToken != "" && !outcome.TokenUpdated {
			refreshed, rejected, rErr := p.RefreshToken(ctx, tok)
			if rErr == nil {
				tok = refreshed
				outcome.TokenUpdated = true
				outcome.UpdatedToken = tok
				st, statusCode, err = p.doJSON(ctx, http.MethodPost, p.baseURL()+"/v2/billing/meter/checkin-activity-status", p.authHeaders(tok.AccessToken), map[string]any{})
				if err != nil {
					outcome.Status = core.StatusError
					outcome.Message = "刷新后查询状态失败: " + err.Error()
					return outcome, err
				}
			} else if rejected {
				outcome.Status = core.StatusAuthExpired
				outcome.AuthExpired = true
				outcome.Message = "会话已失效，请重新登录"
				return outcome, core.ErrAuthExpired
			}
		}
		if statusCode == http.StatusUnauthorized || isDeadSession(st) {
			outcome.Status = core.StatusAuthExpired
			outcome.AuthExpired = true
			outcome.Message = "会话已失效，请重新登录"
			return outcome, core.ErrAuthExpired
		}
	}

	r, rCode, err := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/v2/billing/meter/daily-checkin", p.authHeaders(tok.AccessToken), map[string]any{})
	if err != nil {
		outcome.Status = core.StatusError
		outcome.Message = "签到请求失败: " + err.Error()
		return outcome, err
	}
	if rCode == http.StatusUnauthorized || isDeadSession(r) {
		outcome.Status = core.StatusAuthExpired
		outcome.AuthExpired = true
		outcome.Message = "会话已失效，请重新登录"
		return outcome, core.ErrAuthExpired
	}

	status, msg, delta, streak := parseCheckinResult(r)
	outcome.Status = status
	outcome.Message = msg
	outcome.Delta = delta
	outcome.StreakDays = streak

	if pts, pErr := p.QueryPoints(ctx, tok); pErr == nil && pts.HasPoints {
		outcome.Points = pts.Points
		outcome.HasPoints = true
	}
	return outcome, nil
}

// QueryPoints 分页拉取全部资源包并计算当前周期剩余总积分。
func (p *Provider) QueryPoints(ctx context.Context, tok core.SecretToken) (core.PointsOutcome, error) {
	now := p.now()
	var total float64
	var collected int
	hasAccounts := false
	var lastResp map[string]any

	for page := 1; page <= creditMaxPages; page++ {
		body := map[string]any{
			"PageNumber":               page,
			"PageSize":                 creditPageSize,
			"ProductCode":              "p_tcaca",
			"Status":                   []int{0, 3},
			"PackageEndTimeRangeBegin": now.Format("2006-01-02 15:04:05"),
			"PackageEndTimeRangeEnd":   now.AddDate(101, 0, 0).Format("2006-01-02 15:04:05"),
		}
		r, _, err := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/v2/billing/meter/get-user-resource", p.authHeaders(tok.AccessToken), body)
		if err != nil {
			if hasAccounts {
				break
			}
			return core.PointsOutcome{}, err
		}
		lastResp = r
		respData := asMap(asMap(asMap(r["data"])["Response"])["Data"])
		if respData == nil {
			break
		}
		rawList, _ := respData["Accounts"].([]any)
		if len(rawList) > 0 {
			hasAccounts = true
		}
		for _, item := range rawList {
			pk := asMap(item)
			if pk == nil {
				continue
			}
			cycleRemain := asFloat(pk["CycleCapacityRemain"])
			hasCycle := asFloat(pk["CycleCapacitySize"]) > 0 || cycleRemain > 0 || asFloat(pk["CycleCapacityUsed"]) > 0
			remain := asFloat(pk["CapacityRemain"])
			if hasCycle {
				remain = cycleRemain
			}
			if remain > 0 {
				total += remain
			}
		}
		collected += len(rawList)
		totalCount := asInt(respData["TotalCount"])
		if collected >= totalCount || len(rawList) == 0 {
			break
		}
	}

	if hasAccounts {
		return core.PointsOutcome{Points: total, HasPoints: true, Detail: fmt.Sprintf("当前积分: %g", total)}, nil
	}
	if lastResp != nil {
		data := asMap(lastResp["data"])
		respData := asMap(asMap(data["Response"])["Data"])
		if respData != nil {
			if v, ok := respData["TotalDosage"]; ok && v != nil {
				pts := asFloat(v)
				return core.PointsOutcome{Points: pts, HasPoints: true, Detail: fmt.Sprintf("当前积分: %g", pts)}, nil
			}
		}
		for _, key := range []string{"credits", "totalCredits", "balance", "TotalCount"} {
			if v, ok := data[key]; ok && v != nil {
				pts := asFloat(v)
				return core.PointsOutcome{Points: pts, HasPoints: true, Detail: fmt.Sprintf("当前积分: %g", pts)}, nil
			}
		}
	}
	return core.PointsOutcome{}, nil
}

func isDeadSession(resp map[string]any) bool {
	if resp == nil {
		return false
	}
	raw, _ := json.Marshal(resp)
	s := string(raw)
	for _, m := range deadMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func parseCheckinResult(r map[string]any) (core.CheckinStatus, string, float64, int) {
	codeVal, hasCode := r["code"]
	code := asInt(codeVal)
	msg := firstNonEmpty(asString(r["message"]), asString(r["msg"]))
	data := asMap(r["data"])
	if (hasCode && (code == 0 || code == 200)) || asBool(r["success"]) {
		credit := asFloat(data["credit"])
		streak := asInt(data["streak_days"])
		if credit > 0 {
			extra := ""
			if streak > 0 {
				extra = fmt.Sprintf("，连续%d天", streak)
			}
			return core.StatusOK, fmt.Sprintf("签到成功 +%g积分%s", credit, extra), credit, streak
		}
		return core.StatusOK, "签到成功", 0, streak
	}
	rawBytes, _ := json.Marshal(r)
	rawStr := strings.ToLower(string(rawBytes))
	msgLower := strings.ToLower(msg)
	for _, kw := range []string{"已签到", "已领取", "明日", "already", "claimed", "checked", "today_checked_in"} {
		if strings.Contains(msgLower, kw) || strings.Contains(rawStr, kw) {
			if asBool(data["today_checked_in"]) || asBool(data["checked_in"]) || msg == "" {
				return core.StatusAlready, "今日已签到", 0, asInt(data["streak_days"])
			}
			return core.StatusAlready, "今日已签到 (" + msg + ")", 0, asInt(data["streak_days"])
		}
	}
	return core.StatusError, fmt.Sprintf("签到结果: code=%d msg=%s", code, msg), 0, 0
}

func extractUIDFromJWT(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payload := parts[1]
	if rem := len(payload) % 4; rem != 0 {
		payload += strings.Repeat("=", 4-rem)
	}
	raw, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	for _, k := range []string{"preferred_username", "uid", "userId", "sub"} {
		if v := asString(obj[k]); v != "" {
			return v
		}
	}
	return ""
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		return fmt.Sprintf("%g", x)
	default:
		return ""
	}
}

func asFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}

func asInt(v any) int {
	return int(asFloat(v))
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func truncateJSON(v any, maxLen int) string {
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

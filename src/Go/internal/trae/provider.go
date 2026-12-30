package trae

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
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
	DefaultBaseURL     = "https://api.trae.cn"
	DefaultAuthBaseURL = "https://api.trae.com.cn"
	DefaultCallbackPort = 18080
	DefaultClientID    = "en1oxy7wnw8j9n"
	DefaultUA          = "Trae/0.1.43"
	refreshMargin      = 24 * time.Hour
)

// Provider 实现字节 Trae 国内版（Trae Work）的登录、续期、签到与积分查询。
type Provider struct {
	BaseURL      string
	AuthBaseURL  string
	CallbackPort int
	UserAgent    string
	HTTPClient   *http.Client
	OpenBrowser  func(url string) error
	Now          func() time.Time
	Sleep        func(ctx context.Context, d time.Duration) error
}

// NewProvider 创建默认配置的 Trae Provider。
func NewProvider() *Provider {
	return &Provider{
		BaseURL:      DefaultBaseURL,
		AuthBaseURL:  DefaultAuthBaseURL,
		CallbackPort: DefaultCallbackPort,
		UserAgent:    DefaultUA,
		HTTPClient:   &http.Client{Timeout: 30 * time.Second},
		OpenBrowser:  openSystemBrowser,
		Now:          time.Now,
		Sleep:        defaultSleep,
	}
}

func (p *Provider) Platform() core.Platform { return core.PlatformTrae }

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

func (p *Provider) callbackPort() int {
	if p.CallbackPort <= 0 {
		return DefaultCallbackPort
	}
	return p.CallbackPort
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

func (p *Provider) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	return defaultSleep(ctx, d)
}

func defaultSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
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

func randomHex16() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ValidateDeviceID 校验 Trae 设备号（15~16 位纯 ASCII 十进制数字）。
func ValidateDeviceID(id string) bool {
	if len(id) != 15 && len(id) != 16 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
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

func (p *Provider) authHeaders(tok core.SecretToken) map[string]string {
	return map[string]string{
		"Content-Type":  "application/json",
		"Authorization": "Cloud-IDE-JWT " + tok.AccessToken,
		"x-device-id":   tok.DeviceID,
		"X-User-Region": "CN",
		"User-Agent":    p.userAgent(),
	}
}

// LoginOAuth 启动本地回调服务并打开浏览器完成 Trae OAuth 登录。
func (p *Provider) LoginOAuth(ctx context.Context, opts core.OAuthOptions) (core.SecretToken, error) {
	explicitDeviceID := strings.TrimSpace(opts.DeviceID)
	if explicitDeviceID != "" && !ValidateDeviceID(explicitDeviceID) {
		return core.SecretToken{}, errors.New("Trae 设备号必须是 15~16 位十进制数字")
	}
	deviceID := explicitDeviceID
	if deviceID == "" {
		deviceID = randomHex16()
	}
	machineID := randomHex16()
	port := p.callbackPort()

	q := url.Values{}
	q.Set("client_id", DefaultClientID)
	q.Set("auth_from", "solo")
	q.Set("login_channel", "native_ide")
	q.Set("plugin_version", "2.3.62834")
	q.Set("auth_callback_url", fmt.Sprintf("http://127.0.0.1:%d/authorize", port))
	q.Set("x_app_version", "0.1.43")
	q.Set("x_app_type", "stable")
	q.Set("device_id", deviceID)
	q.Set("machine_id", machineID)
	loginURL := "https://www.trae.cn/authorization?" + q.Encode()

	resultCh := make(chan map[string]string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		params := map[string]string{}
		for k, vals := range r.URL.Query() {
			if len(vals) > 0 {
				params[k] = vals[0]
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body style='font-family:sans-serif;text-align:center;padding:40px'><h2>登录成功</h2><p>CheckinPulse 已捕获登录凭证，现在可以关闭此页面返回应用。</p></body></html>"))
		select {
		case resultCh <- params:
		default:
		}
	})

	srv := &http.Server{
		Addr:    fmt.Sprintf("127.0.0.1:%d", port),
		Handler: mux,
	}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if opts.OnAuthURL != nil {
		opts.OnAuthURL(loginURL)
	}
	if p.OpenBrowser != nil {
		_ = p.OpenBrowser(loginURL)
	}

	var cb map[string]string
	select {
	case err := <-errCh:
		return core.SecretToken{}, fmt.Errorf("本地回调端口 %d 监听失败: %w", port, err)
	case cb = <-resultCh:
	case <-ctx.Done():
		return core.SecretToken{}, errors.New("登录已取消或超时，请重试")
	}

	refreshToken := firstNonEmpty(cb["refreshToken"], cb["refresh_token"], cb["data"])
	var userInfo, userJWT map[string]any
	if raw := cb["userInfo"]; raw != "" {
		if unesc, err := url.QueryUnescape(raw); err == nil {
			_ = json.Unmarshal([]byte(unesc), &userInfo)
		}
	}
	if raw := cb["userJwt"]; raw != "" {
		if unesc, err := url.QueryUnescape(raw); err == nil {
			_ = json.Unmarshal([]byte(unesc), &userJWT)
		}
	}
	accessToken := firstNonEmpty(asString(userJWT["Token"]), asString(userJWT["token"]), asString(userJWT["AccessToken"]))
	userID := firstNonEmpty(asString(userInfo["UserID"]), asString(userJWT["UserID"]))
	screenName := firstNonEmpty(asString(userInfo["ScreenName"]), asString(userInfo["screenName"]))
	boundDeviceID := explicitDeviceID
	if boundDeviceID == "" {
		boundDeviceID = firstNonEmpty(asString(userJWT["BoundDeviceID"]), cb["BoundDeviceID"])
	}
	var expiresAt int64

	if accessToken == "" && refreshToken != "" {
		exchResp, _, err := p.exchangeToken(ctx, refreshToken, userID)
		if err != nil {
			return core.SecretToken{}, err
		}
		res := firstMap(asMap(exchResp["Result"]), asMap(exchResp["data"]))
		accessToken = firstNonEmpty(asString(res["Token"]), asString(res["AccessToken"]), asString(res["access_token"]))
		if nr := firstNonEmpty(asString(res["RefreshToken"]), asString(res["refresh_token"])); nr != "" {
			refreshToken = nr
		}
		if explicitDeviceID == "" {
			if bd := asString(res["BoundDeviceID"]); ValidateDeviceID(bd) {
				boundDeviceID = bd
			}
		}
		expiresAt = parseExpireTimestamp(res["TokenExpireAt"], p.now())
	} else if accessToken != "" {
		expiresAt = parseExpireTimestamp(firstNonNil(userJWT["TokenExpireAt"], cb["refreshExpireAt"]), p.now())
	}

	if accessToken == "" || refreshToken == "" {
		return core.SecretToken{}, errors.New("无法从 Trae 回调中提取有效 Token")
	}
	if userID == "" {
		userID = extractUserIDFromJWT(accessToken)
	}
	boundDeviceID = resolveDeviceID(userID, boundDeviceID)
	if boundDeviceID == "" {
		return core.SecretToken{}, errors.New(missingDevice)
	}
	return core.SecretToken{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresAt:    expiresAt,
		UID:          userID,
		DeviceID:     boundDeviceID,
		MachineID:    machineID,
		ScreenName:   screenName,
	}, nil
}

func (p *Provider) exchangeToken(ctx context.Context, refreshToken, userID string) (map[string]any, int, error) {
	body := map[string]any{
		"ClientID":     DefaultClientID,
		"RefreshToken": refreshToken,
		"ClientSecret": "-",
		"UserID":       userID,
	}
	return p.doJSON(
		ctx,
		http.MethodPost,
		p.authBaseURL()+"/cloudide/api/v3/trae/oauth/ExchangeToken",
		map[string]string{"Content-Type": "application/json"},
		body,
	)
}

// ValidateToken 校验手动导入的 Trae Token / RefreshToken。
func (p *Provider) ValidateToken(ctx context.Context, tok core.SecretToken) (core.SecretToken, error) {
	if tok.DeviceID != "" && !ValidateDeviceID(tok.DeviceID) {
		return tok, errors.New("Trae 设备号必须是 15~16 位十进制数字")
	}
	if tok.UID == "" && tok.AccessToken != "" {
		tok.UID = extractUserIDFromJWT(tok.AccessToken)
	}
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
	tok.DeviceID = resolveDeviceID(tok.UID, tok.DeviceID)
	if tok.DeviceID == "" {
		return tok, errors.New(missingDevice)
	}
	st, _, err := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/trae/api/v2/ug/checkin_credits/status", p.authHeaders(tok), map[string]any{})
	if err != nil {
		return tok, err
	}
	if asInt(st["code"]) == 1001 {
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

// RefreshToken 调用 Trae ExchangeToken 接口续期。
func (p *Provider) RefreshToken(ctx context.Context, tok core.SecretToken) (core.SecretToken, bool, error) {
	if tok.RefreshToken == "" {
		return tok, true, core.ErrAuthExpired
	}
	resp, _, err := p.exchangeToken(ctx, tok.RefreshToken, tok.UID)
	if err != nil {
		return tok, false, err
	}
	res := firstMap(asMap(resp["Result"]), asMap(resp["data"]))
	newAccess := firstNonEmpty(asString(res["Token"]), asString(res["AccessToken"]), asString(res["access_token"]))
	if newAccess == "" {
		errCode := asString(asMap(asMap(resp["ResponseMetadata"])["Error"])["Code"])
		rejected := errCode != ""
		return tok, rejected, fmt.Errorf("Trae 刷新 Token 失败: %s", truncateJSON(resp, 160))
	}
	newRefresh := firstNonEmpty(asString(res["RefreshToken"]), asString(res["refresh_token"]), tok.RefreshToken)
	tok.AccessToken = newAccess
	tok.RefreshToken = newRefresh
	tok.ExpiresAt = parseExpireTimestamp(firstNonNil(res["TokenExpireAt"], res["expiresAt"]), p.now())
	if tok.UID == "" {
		tok.UID = extractUserIDFromJWT(newAccess)
	}
	if !ValidateDeviceID(tok.DeviceID) {
		if bd := asString(res["BoundDeviceID"]); ValidateDeviceID(bd) {
			tok.DeviceID = bd
		}
	}
	return tok, false, nil
}

func (p *Provider) needsRefresh(tok core.SecretToken) bool {
	if tok.ExpiresAt <= 0 {
		return false
	}
	return time.Unix(tok.ExpiresAt, 0).Sub(p.now()) < refreshMargin
}

// Checkin 执行 Trae 每日签到并回读剩余积分。
func (p *Provider) Checkin(ctx context.Context, tok core.SecretToken) (core.CheckinOutcome, error) {
	outcome := core.CheckinOutcome{}

	if tok.UID == "" {
		tok.UID = extractUserIDFromJWT(tok.AccessToken)
	}

	refreshRejected := false
	if p.needsRefresh(tok) {
		refreshed, rejected, err := p.RefreshToken(ctx, tok)
		if err == nil {
			tok = refreshed
			outcome.TokenUpdated = true
			outcome.UpdatedToken = tok
		} else {
			refreshRejected = rejected
			if rejected && tok.ExpiresAt > 0 && tok.ExpiresAt <= p.now().Unix() {
				outcome.Status = core.StatusAuthExpired
				outcome.AuthExpired = true
				outcome.Message = "Token 失效，请重新登录"
				return outcome, core.ErrAuthExpired
			}
		}
	}

	if !ValidateDeviceID(tok.DeviceID) {
		tok.DeviceID = resolveDeviceID(tok.UID, tok.DeviceID)
		if tok.DeviceID == "" {
			outcome.Status = core.StatusError
			outcome.Message = missingDevice
			outcome.NoRetry = true
			return outcome, nil
		}
		outcome.TokenUpdated = true
		outcome.UpdatedToken = tok
	}

	handleAuth := func(where string) bool {
		if refreshRejected || tok.RefreshToken == "" {
			outcome.Status = core.StatusAuthExpired
			outcome.AuthExpired = true
			outcome.Message = where + "认证失败，请重新登录"
			return false
		}
		refreshed, rejected, err := p.RefreshToken(ctx, tok)
		if err != nil {
			refreshRejected = rejected
			if rejected {
				outcome.Status = core.StatusAuthExpired
				outcome.AuthExpired = true
				outcome.Message = "Token 失效，请重新登录"
			} else {
				outcome.Status = core.StatusError
				outcome.Message = where + "认证失败且刷新未成功: " + err.Error()
			}
			return false
		}
		tok = refreshed
		outcome.TokenUpdated = true
		outcome.UpdatedToken = tok
		return true
	}

	// 1. 先查状态
	st, _, err := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/trae/api/v2/ug/checkin_credits/status", p.authHeaders(tok), map[string]any{})
	if err != nil {
		outcome.Status = core.StatusError
		outcome.Message = "查询状态失败: " + err.Error()
		return outcome, err
	}
	if asInt(st["code"]) == 1001 {
		if !handleAuth("查询状态") {
			if outcome.AuthExpired {
				return outcome, core.ErrAuthExpired
			}
			return outcome, nil
		}
		st, _, err = p.doJSON(ctx, http.MethodPost, p.baseURL()+"/trae/api/v2/ug/checkin_credits/status", p.authHeaders(tok), map[string]any{})
		if err != nil {
			outcome.Status = core.StatusError
			outcome.Message = "刷新后查询状态失败: " + err.Error()
			return outcome, err
		}
		if asInt(st["code"]) == 1001 {
			outcome.Status = core.StatusAuthExpired
			outcome.AuthExpired = true
			outcome.Message = "认证失败，无法确认领取状态"
			return outcome, core.ErrAuthExpired
		}
	}

	if asBool(st["checked_in"]) {
		cr := asFloat(st["credits"])
		msg := "今日已领取"
		if cr > 0 {
			msg = fmt.Sprintf("今日已领取 (+%g)", cr)
		}
		outcome.Status = core.StatusAlready
		outcome.Message = msg
		if pts, pErr := p.QueryPoints(ctx, tok); pErr == nil && pts.HasPoints {
			outcome.Points = pts.Points
			outcome.HasPoints = true
		}
		return outcome, nil
	}

	// 2. 执行领取（9074 限流最多重试 3 次；1001 刷新重试一次）
	const claimRetries = 3
	var claimResp map[string]any
	authRetried := false
	for attempt := 1; attempt <= claimRetries; attempt++ {
		if attempt > 1 {
			if st2, _, sErr := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/trae/api/v2/ug/checkin_credits/status", p.authHeaders(tok), map[string]any{}); sErr == nil && asBool(st2["checked_in"]) {
				outcome.Status = core.StatusAlready
				outcome.Message = "今日已领取（重试前确认）"
				if pts, pErr := p.QueryPoints(ctx, tok); pErr == nil && pts.HasPoints {
					outcome.Points = pts.Points
					outcome.HasPoints = true
				}
				return outcome, nil
			}
		}
		r, _, cErr := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/trae/api/v2/ug/checkin_credits/claim", p.authHeaders(tok), map[string]any{})
		if cErr != nil {
			outcome.Status = core.StatusError
			outcome.Message = "领取请求失败: " + cErr.Error()
			return outcome, cErr
		}
		claimResp = r
		code := asInt(r["code"])
		if code == 9074 && attempt < claimRetries {
			wait := time.Duration(20*attempt) * time.Second
			if err := p.sleep(ctx, wait); err != nil {
				outcome.Status = core.StatusError
				outcome.Message = "等待限流重试被取消"
				return outcome, err
			}
			continue
		}
		if code == 1001 && !authRetried {
			if !handleAuth("领取") {
				if outcome.AuthExpired {
					return outcome, core.ErrAuthExpired
				}
				return outcome, nil
			}
			authRetried = true
			continue
		}
		break
	}

	status, msg, authExp := parseClaimResult(claimResp)
	outcome.NoRetry = asInt(claimResp["code"]) == 9095 || asInt(claimResp["code"]) == 9074
	outcome.Status = status
	outcome.Message = msg
	outcome.AuthExpired = authExp
	if authExp {
		return outcome, core.ErrAuthExpired
	}
	if pts, pErr := p.QueryPoints(ctx, tok); pErr == nil && pts.HasPoints {
		outcome.Points = pts.Points
		outcome.HasPoints = true
	}
	return outcome, nil
}

// QueryPoints 查询 Trae 权益包真实剩余积分（credits_limit - usage.credits_amount）。
func (p *Provider) QueryPoints(ctx context.Context, tok core.SecretToken) (core.PointsOutcome, error) {
	r, _, err := p.doJSON(ctx, http.MethodPost, p.baseURL()+"/trae/api/v2/pay/ide_user_ent_usage", p.authHeaders(tok), map[string]any{})
	if err != nil {
		return core.PointsOutcome{}, err
	}
	packs, _ := r["user_entitlement_pack_list"].([]any)
	if len(packs) > 0 {
		var total float64
		parts := []string{}
		for _, item := range packs {
			pk := asMap(item)
			if pk == nil {
				continue
			}
			quota := asMap(asMap(pk["entitlement_base_info"])["quota"])
			if quota == nil {
				quota = asMap(pk["quota"])
			}
			limit := asFloat(quota["credits_limit"])
			used := asFloat(asMap(pk["usage"])["credits_amount"])
			rem := limit - used
			if rem > 0 {
				total += rem
				if len(parts) < 3 {
					name := firstNonEmpty(asString(pk["group_name"]), asString(pk["display_desc"]))
					if name != "" {
						parts = append(parts, fmt.Sprintf("%s=%g", name, rem))
					}
				}
			}
		}
		detail := fmt.Sprintf("当前积分: %g", total)
		if len(parts) > 0 {
			detail += " (" + strings.Join(parts, ", ") + ")"
		}
		return core.PointsOutcome{Points: total, HasPoints: true, Detail: detail}, nil
	}

	data := firstMap(asMap(r["data"]), asMap(r["Result"]))
	for _, k := range []string{"credits", "balance", "totalCredits", "workCredits"} {
		if v, ok := data[k]; ok && v != nil {
			pts := asFloat(v)
			return core.PointsOutcome{Points: pts, HasPoints: true, Detail: fmt.Sprintf("当前积分: %g", pts)}, nil
		}
	}
	return core.PointsOutcome{}, nil
}

func parseClaimResult(r map[string]any) (core.CheckinStatus, string, bool) {
	if len(r) == 0 {
		return core.StatusError, "领取请求无响应", false
	}
	codeVal, hasCode := r["code"]
	code := asInt(codeVal)
	msg := firstNonEmpty(asString(r["message"]), asString(r["Message"]))
	data := firstMap(asMap(r["data"]), asMap(r["Result"]))

	if code == 9095 {
		return core.StatusError, "设备今日已被其他账号使用，本账号未领取 (9095)", false
	}
	if (hasCode && (code == 0 || code == 200)) || asBool(r["success"]) || asBool(data["success"]) {
		return core.StatusOK, "领取成功", false
	}
	if code == 9074 {
		return core.StatusError, fmt.Sprintf("服务端限流，领取失败 (%s)", msg), false
	}
	rawBytes, _ := json.Marshal(r)
	rawStr := strings.ToLower(string(rawBytes))
	msgLower := strings.ToLower(msg)
	for _, kw := range []string{"已签到", "已领取", "明日再来", "already", "checked", "claimed"} {
		if strings.Contains(msgLower, kw) || strings.Contains(rawStr, kw) {
			if msg != "" {
				return core.StatusAlready, "今日已领取 (" + msg + ")", false
			}
			return core.StatusAlready, "今日已领取", false
		}
	}
	if code == 1001 {
		return core.StatusAuthExpired, "认证失败，无法确认领取状态 (" + msg + ")", true
	}
	return core.StatusError, fmt.Sprintf("领取结果: code=%d msg=%s", code, msg), false
}

func parseExpireTimestamp(raw any, now time.Time) int64 {
	v := asFloat(raw)
	if v <= 0 {
		return now.Add(time.Hour).Unix()
	}
	if v > 1e12 {
		v = v / 1000
	}
	return int64(v)
}

func extractUserIDFromJWT(token string) string {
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
	if data := asMap(obj["data"]); data != nil {
		if id := firstNonEmpty(asString(data["id"]), asString(data["UserID"])); id != "" {
			return id
		}
	}
	return firstNonEmpty(asString(obj["UserID"]), asString(obj["userId"]))
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func firstMap(maps ...map[string]any) map[string]any {
	for _, m := range maps {
		if m != nil {
			return m
		}
	}
	return nil
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		return fmt.Sprintf("%.0f", x)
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
	case string:
		var f float64
		_, _ = fmt.Sscanf(strings.TrimSpace(x), "%f", &f)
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

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func truncateJSON(v any, maxLen int) string {
	b, _ := json.Marshal(v)
	s := string(b)
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

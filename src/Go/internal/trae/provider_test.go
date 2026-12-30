package trae

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"checkinpulse/internal/core"
)

func TestTraeOAuthDevice(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	for _, tc := range []struct{ name, explicit, bound, want string }{
		{"server", "", "1234567890123456", "1234567890123456"},
		{"explicit", "111111111111111", "1234567890123456", "111111111111111"},
		{"temporary", "", "0123456789abcdef0123456789abcdef", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProvider()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			p.CallbackPort = listener.Addr().(*net.TCPAddr).Port
			listener.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			p.OpenBrowser = func(target string) error {
				u, err := url.Parse(target)
				if err != nil {
					t.Fatal(err)
				}
				params := url.Values{}
				params.Set("refreshToken", "test-refresh")
				params.Set("userJwt", `{"Token":"test-access","UserID":"me","BoundDeviceID":"`+tc.bound+`"}`)
				callback := u.Query().Get("auth_callback_url") + "?" + params.Encode()
				for ctx.Err() == nil {
					req, err := http.NewRequestWithContext(ctx, "GET", callback, nil)
					if err != nil {
						t.Fatal(err)
					}
					resp, err := http.DefaultClient.Do(req)
					if err == nil {
						resp.Body.Close()
						return nil
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatal("OAuth 本地回调失败")
				return ctx.Err()
			}
			tok, err := p.LoginOAuth(ctx, core.OAuthOptions{DeviceID: tc.explicit})
			if tc.want == "" {
				if err == nil || err.Error() != missingDevice {
					t.Fatal("不应将临时标识保存为签到设备号")
				}
			} else if err != nil || tok.DeviceID != tc.want {
				t.Fatal("OAuth 设备号选择错误")
			}
		})
	}
}

func TestTraeDeviceResolution(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	dir := filepath.Join(root, "TRAE SOLO CN", "logs", "20261230T080000")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "alog.log")
	rows := "[info] client {\"userId\":\"other\",\"deviceId\":\"999999999999999\"}\n" +
		"[info] client {\"userId\":\"me\",\"deviceId\":\"1234567890123456\"}\n"
	if err := os.WriteFile(log, []byte(rows), 0600); err != nil {
		t.Fatal(err)
	}
	if resolveDeviceID("me", "legacy") != "1234567890123456" ||
		resolveDeviceID("me", "111111111111111") != "111111111111111" ||
		resolveDeviceID("missing", "") != "" || resolveDeviceID("", "") != "" {
		t.Fatal("设备号未按账号匹配或覆盖了有效绑定")
	}
	if err := os.WriteFile(log, []byte(rows+"{\"userId\":\"me\",\"deviceId\":\"555555555555555\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if resolveDeviceID("me", "") != "" {
		t.Fatal("匹配到多个设备时应要求手动填写")
	}
}

func TestTraeLegacyDevice(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-device-id") != "1234567890123456" {
			t.Error("不应使用临时 OAuth 标识请求签到")
		}
		_, _ = w.Write([]byte(`{"checked_in":true}`))
	}))
	defer srv.Close()
	p := NewProvider()
	p.BaseURL = srv.URL
	tok := core.SecretToken{UID: "me", DeviceID: "0123456789abcdef0123456789abcdef"}
	out, err := p.Checkin(context.Background(), tok)
	if err != nil || out.Status != core.StatusError || !out.NoRetry {
		t.Fatal("无匹配设备时不应继续签到或重复尝试")
	}
	dir := filepath.Join(root, "Trae CN", "logs", "20261230T080000")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "alog.log"), []byte(`[info] {"userId":"me","deviceId":"1234567890123456"}`), 0600); err != nil {
		t.Fatal(err)
	}
	out, err = p.Checkin(context.Background(), tok)
	if err != nil || out.Status != core.StatusAlready || !out.TokenUpdated || out.UpdatedToken.DeviceID != "1234567890123456" {
		t.Fatal("旧账号设备号应在签到时自动修复并回写")
	}
}

func TestTraeAlreadyCheckedSkipsClaim(t *testing.T) {
	claimCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/trae/api/v2/ug/checkin_credits/status":
			_, _ = w.Write([]byte(`{"code":0,"checked_in":true,"credits":100}`))
		case "/trae/api/v2/ug/checkin_credits/claim":
			claimCalled = true
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/trae/api/v2/pay/ide_user_ent_usage":
			_, _ = w.Write([]byte(`{"user_entitlement_pack_list":[
				{"group_name":"用户福利","entitlement_base_info":{"quota":{"credits_limit":2000}},"usage":{"credits_amount":300}},
				{"group_name":"每月登录","entitlement_base_info":{"quota":{"credits_limit":500}},"usage":{"credits_amount":500}}
			]}`))
		}
	}))
	defer srv.Close()

	p := NewProvider()
	p.BaseURL = srv.URL
	p.AuthBaseURL = srv.URL
	p.Sleep = func(_ context.Context, _ time.Duration) error { return nil }

	out, err := p.Checkin(context.Background(), core.SecretToken{
		AccessToken: "jwt-tok",
		DeviceID:    "1234567890123456",
	})
	if err != nil {
		t.Fatalf("Checkin 失败: %v", err)
	}
	if claimCalled {
		t.Fatal("status 已签到时不应再调用 claim")
	}
	if out.Status != core.StatusAlready || out.Points != 1700 {
		t.Fatalf("结果不符合预期: %+v", out)
	}
}

func TestTraeRateLimitRetryAndDeviceConflict(t *testing.T) {
	attempts := 0
	mode := "9074_then_ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/trae/api/v2/ug/checkin_credits/status":
			_, _ = w.Write([]byte(`{"code":0,"checked_in":false}`))
		case "/trae/api/v2/ug/checkin_credits/claim":
			attempts++
			if mode == "9095" {
				_, _ = w.Write([]byte(`{"code":9095,"message":"device used"}`))
				return
			}
			if attempts == 1 {
				_, _ = w.Write([]byte(`{"code":9074,"message":"当前参与用户太多"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"success":true}`))
		case "/trae/api/v2/pay/ide_user_ent_usage":
			_, _ = w.Write([]byte(`{"user_entitlement_pack_list":[]}`))
		}
	}))
	defer srv.Close()

	p := NewProvider()
	p.BaseURL = srv.URL
	p.AuthBaseURL = srv.URL
	p.Sleep = func(_ context.Context, _ time.Duration) error { return nil }

	out, err := p.Checkin(context.Background(), core.SecretToken{
		AccessToken: "jwt-tok",
		DeviceID:    "123456789012345",
	})
	if err != nil || out.Status != core.StatusOK || attempts != 2 {
		t.Fatalf("9074 重试后应成功: out=%+v attempts=%d err=%v", out, attempts, err)
	}

	mode = "9095"
	out, err = p.Checkin(context.Background(), core.SecretToken{
		AccessToken: "jwt-tok",
		DeviceID:    "123456789012345",
	})
	if err != nil || out.Status != core.StatusError {
		t.Fatalf("9095 应返回错误状态: out=%+v err=%v", out, err)
	}
}

func TestTraeAuthRefreshAndRejected(t *testing.T) {
	now := time.Date(2026, 12, 30, 8, 30, 0, 0, time.Local)
	rejectRefresh := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cloudide/api/v3/trae/oauth/ExchangeToken":
			if rejectRefresh {
				_, _ = w.Write([]byte(`{"ResponseMetadata":{"Error":{"Code":"20101","Message":"refresh token invalid"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"Result":{"Token":"new-jwt","RefreshToken":"new-ref","TokenExpireAt":1893456000000}}`))
		case "/trae/api/v2/ug/checkin_credits/status":
			if r.Header.Get("Authorization") != "Cloud-IDE-JWT new-jwt" {
				_, _ = w.Write([]byte(`{"code":1001,"message":"not able to authenticate"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"checked_in":false}`))
		case "/trae/api/v2/ug/checkin_credits/claim":
			_, _ = w.Write([]byte(`{"code":0,"success":true}`))
		case "/trae/api/v2/pay/ide_user_ent_usage":
			_, _ = w.Write([]byte(`{"user_entitlement_pack_list":[]}`))
		}
	}))
	defer srv.Close()

	p := NewProvider()
	p.BaseURL = srv.URL
	p.AuthBaseURL = srv.URL
	p.Now = func() time.Time { return now }
	p.Sleep = func(_ context.Context, _ time.Duration) error { return nil }

	// 1001 刷新成功并完成签到
	out, err := p.Checkin(context.Background(), core.SecretToken{
		AccessToken:  "old-jwt",
		RefreshToken: "old-ref",
		ExpiresAt:    now.Add(48 * time.Hour).Unix(),
		DeviceID:     "1234567890123456",
	})
	if err != nil || out.Status != core.StatusOK || !out.TokenUpdated {
		t.Fatalf("1001 刷新重试失败: out=%+v err=%v", out, err)
	}

	// refreshRejected 返回 auth_expired
	rejectRefresh = true
	out, err = p.Checkin(context.Background(), core.SecretToken{
		AccessToken:  "old-jwt",
		RefreshToken: "bad-ref",
		ExpiresAt:    now.Add(48 * time.Hour).Unix(),
		DeviceID:     "1234567890123456",
	})
	if err == nil || out.Status != core.StatusAuthExpired || !out.AuthExpired {
		t.Fatalf("期望 auth_expired: out=%+v err=%v", out, err)
	}
}

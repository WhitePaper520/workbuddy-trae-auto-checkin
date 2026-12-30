package workbuddy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"checkinpulse/internal/core"
)

func TestCheckinSuccessAndPagedCredits(t *testing.T) {
	now := time.Date(2026, 12, 30, 8, 30, 0, 0, time.Local)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); !strings.HasPrefix(got, "Bearer ") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":401,"message":"missing bearer"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/billing/meter/checkin-activity-status":
			_, _ = w.Write([]byte(`{"code":0,"data":{"today_checked_in":false}}`))
		case "/v2/billing/meter/daily-checkin":
			_, _ = w.Write([]byte(`{"code":0,"data":{"credit":100,"streak_days":6}}`))
		case "/v2/billing/meter/get-user-resource":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if asInt(body["PageNumber"]) == 1 {
				// 第一个包有周期指标（应取 CycleCapacityRemain=0，而不是 CapacityRemain=500）
				// 第二个包无周期指标（应取 CapacityRemain=200）
				_, _ = w.Write([]byte(`{"data":{"Response":{"Data":{"TotalCount":3,"Accounts":[
					{"CycleCapacitySize":500,"CycleCapacityUsed":500,"CycleCapacityRemain":0,"CapacityRemain":500},
					{"CycleCapacitySize":0,"CycleCapacityUsed":0,"CycleCapacityRemain":0,"CapacityRemain":200}
				]}}}}`))
			} else {
				_, _ = w.Write([]byte(`{"data":{"Response":{"Data":{"TotalCount":3,"Accounts":[
					{"CycleCapacitySize":1000,"CycleCapacityUsed":100,"CycleCapacityRemain":900,"CapacityRemain":900}
				]}}}}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := NewProvider()
	p.BaseURL = srv.URL
	p.AuthBaseURL = srv.URL
	p.Now = func() time.Time { return now }

	out, err := p.Checkin(context.Background(), core.SecretToken{
		AccessToken: "valid-token",
		ExpiresAt:   now.Add(48 * time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("Checkin 失败: %v", err)
	}
	if out.Status != core.StatusOK || out.Delta != 100 || out.StreakDays != 6 {
		t.Fatalf("签到解析异常: %+v", out)
	}
	if !out.HasPoints || out.Points != 1100 {
		t.Fatalf("分页积分计算异常: got %g want 1100", out.Points)
	}
}

func TestCheckinAlreadyAndDeadSession(t *testing.T) {
	mode := "already"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/billing/meter/checkin-activity-status":
			if mode == "dead" {
				_, _ = w.Write([]byte(`{"code":12153,"message":"Offline user session not found"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/v2/billing/meter/daily-checkin":
			_, _ = w.Write([]byte(`{"code":10001,"message":"今日已签到","data":{"today_checked_in":true}}`))
		case "/v2/billing/meter/get-user-resource":
			_, _ = w.Write([]byte(`{"data":{"Response":{"Data":{"TotalCount":0,"Accounts":[]}}}}`))
		}
	}))
	defer srv.Close()

	p := NewProvider()
	p.BaseURL = srv.URL
	p.AuthBaseURL = srv.URL

	out, err := p.Checkin(context.Background(), core.SecretToken{AccessToken: "tok"})
	if err != nil || out.Status != core.StatusAlready {
		t.Fatalf("期望 StatusAlready，实际 out=%+v err=%v", out, err)
	}

	mode = "dead"
	out, err = p.Checkin(context.Background(), core.SecretToken{AccessToken: "tok"})
	if err == nil || out.Status != core.StatusAuthExpired || !out.AuthExpired {
		t.Fatalf("期望 StatusAuthExpired，实际 out=%+v err=%v", out, err)
	}
}

func TestAutoRefreshBeforeCheckin(t *testing.T) {
	now := time.Date(2026, 12, 30, 8, 30, 0, 0, time.Local)
	refreshed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v2/plugin/auth/token/refresh":
			refreshed = true
			_, _ = w.Write([]byte(`{"code":0,"data":{"accessToken":"new-acc","refreshToken":"new-ref","expiresIn":604800}}`))
		case "/v2/billing/meter/checkin-activity-status":
			if r.Header.Get("Authorization") != "Bearer new-acc" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/v2/billing/meter/daily-checkin":
			_, _ = w.Write([]byte(`{"code":0,"data":{"credit":50,"streak_days":1}}`))
		case "/v2/billing/meter/get-user-resource":
			_, _ = w.Write([]byte(`{"data":{"Response":{"Data":{"TotalCount":0,"Accounts":[]}}}}`))
		}
	}))
	defer srv.Close()

	p := NewProvider()
	p.BaseURL = srv.URL
	p.AuthBaseURL = srv.URL
	p.Now = func() time.Time { return now }

	out, err := p.Checkin(context.Background(), core.SecretToken{
		AccessToken:  "old-acc",
		RefreshToken: "old-ref",
		ExpiresAt:    now.Add(1 * time.Hour).Unix(), // 小于 24h，触发自动刷新
	})
	if err != nil {
		t.Fatalf("刷新后签到失败: %v", err)
	}
	if !refreshed || !out.TokenUpdated || out.UpdatedToken.AccessToken != "new-acc" {
		t.Fatalf("未正确执行 Token 自动刷新: refreshed=%v out=%+v", refreshed, out)
	}
}

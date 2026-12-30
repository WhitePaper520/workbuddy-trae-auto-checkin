package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeProvider struct {
	platform Platform
	mu       sync.Mutex
	calls    int
	fn       func(ctx context.Context, tok SecretToken, call int) (CheckinOutcome, error)
}

func (f *fakeProvider) Platform() Platform { return f.platform }

func (f *fakeProvider) LoginOAuth(_ context.Context, _ OAuthOptions) (SecretToken, error) {
	return SecretToken{AccessToken: "oauth-secret-123456", RefreshToken: "oauth-refresh-654321", UID: "u1"}, nil
}

func (f *fakeProvider) ValidateToken(_ context.Context, tok SecretToken) (SecretToken, error) {
	if tok.AccessToken == "" && tok.RefreshToken == "" {
		return tok, errors.New("empty token")
	}
	return tok, nil
}

func (f *fakeProvider) RefreshToken(_ context.Context, tok SecretToken) (SecretToken, bool, error) {
	return tok, false, nil
}

func (f *fakeProvider) Checkin(ctx context.Context, tok SecretToken) (CheckinOutcome, error) {
	f.mu.Lock()
	f.calls++
	c := f.calls
	f.mu.Unlock()
	return f.fn(ctx, tok, c)
}

func (f *fakeProvider) QueryPoints(_ context.Context, _ SecretToken) (PointsOutcome, error) {
	return PointsOutcome{Points: 100, HasPoints: true}, nil
}

type fakeNotifier struct {
	mu         sync.Mutex
	summaries  []RunSummary
	authAlerts []string
	infos      []string
}

func (n *fakeNotifier) NotifySummary(s RunSummary) {
	n.mu.Lock()
	n.summaries = append(n.summaries, s)
	n.mu.Unlock()
}

func (n *fakeNotifier) NotifyAuthAlert(_ Account, reason string) {
	n.mu.Lock()
	n.authAlerts = append(n.authAlerts, reason)
	n.mu.Unlock()
}

func (n *fakeNotifier) NotifyInfo(title, msg string) {
	n.mu.Lock()
	n.infos = append(n.infos, title+":"+msg)
	n.mu.Unlock()
}

func testCipher() Cipher {
	return Cipher{
		Protect: func(b []byte) ([]byte, error) {
			out := make([]byte, len(b))
			for i := range b {
				out[i] = b[i] ^ 0x5A
			}
			return out, nil
		},
		Unprotect: func(b []byte) ([]byte, error) {
			out := make([]byte, len(b))
			for i := range b {
				out[i] = b[i] ^ 0x5A
			}
			return out, nil
		},
	}
}

func TestDPAPIRoundTripWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("仅在 Windows 验证 DPAPI")
	}
	plain := []byte(`{"accessToken":"top-secret-token-value"}`)
	enc, err := ProtectDPAPI(plain)
	if err != nil {
		t.Fatalf("ProtectDPAPI 失败: %v", err)
	}
	if string(enc) == string(plain) {
		t.Fatal("密文不应与明文相同")
	}
	dec, err := UnprotectDPAPI(enc)
	if err != nil {
		t.Fatalf("UnprotectDPAPI 失败: %v", err)
	}
	if string(dec) != string(plain) {
		t.Fatalf("解密不一致: got %q want %q", dec, plain)
	}
}

func TestStoragePersistenceAndSanitize(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenStorage(dir, testCipher())
	if err != nil {
		t.Fatalf("OpenStorage 失败: %v", err)
	}
	secret := "SUPER_SECRET_ACCESS_TOKEN_123456"
	acc := Account{
		ID:         "acc-1",
		Platform:   PlatformWorkBuddy,
		Label:      "主力号",
		Enabled:    true,
		AuthStatus: AuthValid,
	}
	tok := SecretToken{AccessToken: secret, RefreshToken: "REFRESH_99887766"}
	if err := st.UpsertAccount(acc, &tok); err != nil {
		t.Fatalf("UpsertAccount 失败: %v", err)
	}
	if err := st.AppendLog(CheckinRecord{
		ID:        "log-1",
		AccountID: "acc-1",
		Message:   "请求失败 token=" + secret,
	}); err != nil {
		t.Fatalf("AppendLog 失败: %v", err)
	}

	// config.json 与 logs.json 中不得出现明文 Token
	cfgBytes, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if strings.Contains(string(cfgBytes), secret) {
		t.Fatal("config.json 泄露了明文 Token")
	}
	logBytes, _ := os.ReadFile(filepath.Join(dir, "logs.json"))
	if strings.Contains(string(logBytes), secret) {
		t.Fatal("logs.json 泄露了明文 Token")
	}
	if !strings.Contains(string(logBytes), "***") {
		t.Fatal("logs.json 未执行脱敏")
	}

	// secrets.dpapi 不应包含明文 Token
	secBytes, _ := os.ReadFile(filepath.Join(dir, "secrets.dpapi"))
	if strings.Contains(string(secBytes), secret) {
		t.Fatal("secrets.dpapi 不应包含明文")
	}

	// 重新加载后应完整恢复
	st2, err := OpenStorage(dir, testCipher())
	if err != nil {
		t.Fatalf("重新 OpenStorage 失败: %v", err)
	}
	gotAcc, gotTok, ok := st2.GetAccount("acc-1")
	if !ok || gotAcc.Label != "主力号" || gotTok.AccessToken != secret {
		t.Fatalf("重新加载数据不一致: ok=%v acc=%+v tok=%+v", ok, gotAcc, gotTok)
	}
	_, _, logs := st2.Snapshot()
	if len(logs) != 1 {
		t.Fatalf("日志数量不正确: %d", len(logs))
	}
	var rawCfg ConfigFile
	if err := json.Unmarshal(cfgBytes, &rawCfg); err != nil {
		t.Fatalf("config.json 非合法 JSON: %v", err)
	}
}

func TestServiceRetryAndNotifications(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenStorage(dir, testCipher())
	if err != nil {
		t.Fatal(err)
	}
	notifier := &fakeNotifier{}
	wb := &fakeProvider{
		platform: PlatformWorkBuddy,
		fn: func(_ context.Context, _ SecretToken, call int) (CheckinOutcome, error) {
			if call == 1 {
				return CheckinOutcome{Status: StatusError, Message: "临时网络抖动"}, nil
			}
			return CheckinOutcome{Status: StatusOK, Message: "签到成功 +100积分", Delta: 100, Points: 500, HasPoints: true}, nil
		},
	}
	tr := &fakeProvider{
		platform: PlatformTrae,
		fn: func(_ context.Context, _ SecretToken, _ int) (CheckinOutcome, error) {
			return CheckinOutcome{Status: StatusAuthExpired, AuthExpired: true, Message: "token 失效"}, ErrAuthExpired
		},
	}
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.Local)
	svc := NewService(ServiceOptions{
		Storage:   st,
		Providers: map[Platform]Provider{PlatformWorkBuddy: wb, PlatformTrae: tr},
		Notifier:  notifier,
		Now:       func() time.Time { return now },
		Sleep:     func(_ context.Context, _ time.Duration) error { return nil },
	})
	_, _ = svc.ImportToken(context.Background(), PlatformWorkBuddy, "WB-1", SecretToken{AccessToken: "wb-tok-123456"}, "")
	_, _ = svc.ImportToken(context.Background(), PlatformTrae, "TR-1", SecretToken{AccessToken: "tr-tok-123456"}, "")

	summary, err := svc.CheckinAll(context.Background(), TriggerAuto, true)
	if err != nil {
		t.Fatalf("CheckinAll 失败: %v", err)
	}
	if summary.OK != 1 || summary.AuthExpired != 1 || summary.Failed != 0 {
		t.Fatalf("汇总结果不符合预期: %+v", summary)
	}
	if wb.calls != 2 {
		t.Fatalf("WorkBuddy 应重试 1 次共调用 2 次，实际 %d", wb.calls)
	}
	if len(notifier.summaries) != 1 {
		t.Fatalf("汇总弹窗应触发 1 次，实际 %d", len(notifier.summaries))
	}
	if len(notifier.authAlerts) != 1 {
		t.Fatalf("AuthExpired 警报应触发 1 次，实际 %d", len(notifier.authAlerts))
	}
}

func TestSchedulerCatchupOnWake(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenStorage(dir, testCipher())
	if err != nil {
		t.Fatal(err)
	}
	wb := &fakeProvider{
		platform: PlatformWorkBuddy,
		fn: func(_ context.Context, _ SecretToken, _ int) (CheckinOutcome, error) {
			return CheckinOutcome{Status: StatusOK, Message: "补签成功", Points: 200, HasPoints: true}, nil
		},
	}
	cur := time.Date(2026, 12, 30, 8, 0, 0, 0, time.Local)
	svc := NewService(ServiceOptions{
		Storage:   st,
		Providers: map[Platform]Provider{PlatformWorkBuddy: wb},
		Now:       func() time.Time { return cur },
		Sleep:     func(_ context.Context, _ time.Duration) error { return nil },
	})
	cfg := DefaultSettings()
	cfg.ScheduleTime = "08:30"
	cfg.RandomDelayMin = 0
	cfg.CatchupOnWake = true
	_, _ = svc.UpdateSettings(cfg)
	_, _ = svc.ImportToken(context.Background(), PlatformWorkBuddy, "WB-1", SecretToken{AccessToken: "wb-tok-123456"}, "")

	// 08:00 尚未到点，不应触发
	if svc.scheduler.EvaluateTick(context.Background(), cur) {
		t.Fatal("08:00 不应触发补签")
	}
	// 模拟休眠唤醒到 10:15
	cur = time.Date(2026, 12, 30, 10, 15, 0, 0, time.Local)
	if !svc.scheduler.EvaluateTick(context.Background(), cur) {
		t.Fatal("10:15 应触发补签/定时签到")
	}
	if wb.calls != 1 {
		t.Fatalf("应调用签到 1 次，实际 %d", wb.calls)
	}
	// 同一天再次 tick 不应重复执行
	if svc.scheduler.EvaluateTick(context.Background(), cur.Add(10*time.Minute)) {
		t.Fatal("同一天已签不应重复触发")
	}
}

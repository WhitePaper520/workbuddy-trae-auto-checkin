package core

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const expiringMargin = 24 * time.Hour

// ServiceOptions 配置核心业务服务依赖。
type ServiceOptions struct {
	Version   string
	Storage   *Storage
	Providers map[Platform]Provider
	Notifier  Notifier
	AutoStart AutoStartManager
	OnChange  func()
	Now       func() time.Time
	Sleep     func(ctx context.Context, d time.Duration) error
}

// Service 为桌面端与 CLI 共用的核心业务逻辑入口。
type Service struct {
	version   string
	storage   *Storage
	providers map[Platform]Provider
	notifier  Notifier
	autoStart AutoStartManager
	onChange  func()
	now       func() time.Time
	sleep     func(ctx context.Context, d time.Duration) error

	mu            sync.Mutex
	busyAll       bool
	busyAccounts  map[string]bool
	loginCancel   context.CancelFunc
	loginPlatform string
	loginURL      string
	scheduler     *Scheduler
}

// NewService 创建 Service 实例并挂载调度器。
func NewService(opts ServiceOptions) *Service {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	sleepFn := opts.Sleep
	if sleepFn == nil {
		sleepFn = defaultSleep
	}
	providers := opts.Providers
	if providers == nil {
		providers = map[Platform]Provider{}
	}
	ver := opts.Version
	if ver == "" {
		ver = "0.1.0"
	}
	s := &Service{
		version:      ver,
		storage:      opts.Storage,
		providers:    providers,
		notifier:     opts.Notifier,
		autoStart:    opts.AutoStart,
		onChange:     opts.OnChange,
		now:          nowFn,
		sleep:        sleepFn,
		busyAccounts: map[string]bool{},
	}
	s.scheduler = newScheduler(s)
	return s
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

// StartScheduler 启动后台定时与补签调度器。
func (s *Service) StartScheduler(ctx context.Context) {
	s.scheduler.Start(ctx)
}

// StopScheduler 停止后台调度器。
func (s *Service) StopScheduler() {
	s.scheduler.Stop()
}

// SetNotifier 允许桌面端在托盘初始化后注入带兜底的通知器。
func (s *Service) SetNotifier(n Notifier) {
	s.mu.Lock()
	s.notifier = n
	s.mu.Unlock()
}

// SetOnChange 设置状态变化通知回调（用于向前端推送实时刷新事件）。
func (s *Service) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *Service) emitChange() {
	s.mu.Lock()
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *Service) getNotifier() Notifier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notifier
}

// DataDir 返回本机数据目录路径。
func (s *Service) DataDir() string {
	return s.storage.Dir()
}

// SyncAutoStart 启动时使配置与 HKCU 注册表实际状态保持一致。
func (s *Service) SyncAutoStart() {
	if s.autoStart == nil {
		return
	}
	enabled, err := s.autoStart.IsEnabled()
	if err != nil {
		return
	}
	cfg := s.storage.Settings()
	if cfg.AutoStart != enabled {
		cfg.AutoStart = enabled
		_ = s.storage.SaveSettings(cfg)
	}
}

// State 返回当前完整 UI 状态快照。
func (s *Service) State() StateSnapshot {
	settings, accounts, logs := s.storage.Snapshot()
	now := s.now()
	today := TodayDate(now)

	// 动态修正授权过期状态显示
	for i := range accounts {
		accounts[i].AuthStatus = evalAuthStatus(accounts[i], now)
	}

	pMap := map[Platform]*PlatformSummary{
		PlatformWorkBuddy: {Platform: PlatformWorkBuddy},
		PlatformTrae:      {Platform: PlatformTrae},
	}
	var totalPoints float64
	var doneToday, enabledTotal, authAlert int
	for _, a := range accounts {
		ps := pMap[a.Platform]
		if ps == nil {
			continue
		}
		ps.Total++
		if a.Enabled {
			ps.Enabled++
			enabledTotal++
		}
		if a.LastCheckinDate == today && (a.LastCheckinStatus == StatusOK || a.LastCheckinStatus == StatusAlready) {
			ps.DoneToday++
			doneToday++
		}
		if a.AuthStatus == AuthExpired {
			ps.AuthExpired++
			authAlert++
		}
		if a.HasPoints {
			ps.TotalPoints += a.LastPoints
			totalPoints += a.LastPoints
		}
	}

	s.mu.Lock()
	busyAll := s.busyAll
	busyIDs := make([]string, 0, len(s.busyAccounts))
	for id := range s.busyAccounts {
		busyIDs = append(busyIDs, id)
	}
	sort.Strings(busyIDs)
	loginPlatform := s.loginPlatform
	loginURL := s.loginURL
	s.mu.Unlock()

	nextRun := s.scheduler.NextRun()
	nextRunText := ""
	var nextRunUnix int64
	if !nextRun.IsZero() {
		nextRunUnix = nextRun.Unix()
		nextRunText = nextRun.In(time.Local).Format("2006-01-02 15:04")
	}

	return StateSnapshot{
		Version:        s.version,
		DataDir:        s.storage.Dir(),
		Today:          today,
		NextRunAt:      nextRunUnix,
		NextRunText:    nextRunText,
		BusyAll:        busyAll,
		BusyAccounts:   busyIDs,
		LoginPlatform:  loginPlatform,
		LoginURL:       loginURL,
		Settings:       settings,
		Accounts:       accounts,
		Logs:           logs,
		Platforms:      []PlatformSummary{*pMap[PlatformWorkBuddy], *pMap[PlatformTrae]},
		TotalPoints:    totalPoints,
		DoneToday:      doneToday,
		EnabledTotal:   enabledTotal,
		AuthAlertCount: authAlert,
		UpdatedAt:      now.Unix(),
	}
}

func evalAuthStatus(a Account, now time.Time) AuthStatus {
	if a.AuthStatus == AuthExpired {
		return AuthExpired
	}
	if a.TokenExpiresAt <= 0 {
		return a.AuthStatus
	}
	rem := time.Unix(a.TokenExpiresAt, 0).Sub(now)
	if rem <= 0 {
		return AuthExpired
	}
	if rem < expiringMargin {
		return AuthExpiring
	}
	return AuthValid
}

// UpdateSettings 更新全局设置并同步开机自启与调度计划。
func (s *Service) UpdateSettings(next Settings) (Settings, error) {
	next = next.Normalize()
	prev := s.storage.Settings()
	if s.autoStart != nil && next.AutoStart != prev.AutoStart {
		if err := s.autoStart.SetEnabled(next.AutoStart); err != nil {
			return prev, fmt.Errorf("更新开机自启失败: %w", err)
		}
	}
	if err := s.storage.SaveSettings(next); err != nil {
		return prev, err
	}
	s.scheduler.Reschedule()
	s.emitChange()
	return next, nil
}

// CancelLogin 取消正在进行的 OAuth 登录流程。
func (s *Service) CancelLogin() {
	s.mu.Lock()
	cancel := s.loginCancel
	s.loginCancel = nil
	s.loginPlatform = ""
	s.loginURL = ""
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		s.emitChange()
	}
}

// LoginOAuth 通过浏览器 OAuth 添加新账号或为已有账号重新授权。
func (s *Service) LoginOAuth(ctx context.Context, platform Platform, label, deviceID, existingAccountID string) (Account, error) {
	prov, ok := s.providers[platform]
	if !ok {
		return Account{}, fmt.Errorf("不支持的平台: %s", platform)
	}
	s.mu.Lock()
	if s.loginCancel != nil {
		s.mu.Unlock()
		return Account{}, errors.New("当前已有正在进行的登录流程，请先完成或取消")
	}
	loginCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	s.loginCancel = cancel
	s.loginPlatform = string(platform)
	s.loginURL = ""
	s.mu.Unlock()
	s.emitChange()

	defer func() {
		cancel()
		s.mu.Lock()
		s.loginCancel = nil
		s.loginPlatform = ""
		s.loginURL = ""
		s.mu.Unlock()
		s.emitChange()
	}()

	tok, err := prov.LoginOAuth(loginCtx, OAuthOptions{
		DeviceID: strings.TrimSpace(deviceID),
		OnAuthURL: func(url string) {
			s.mu.Lock()
			s.loginURL = url
			s.mu.Unlock()
			s.emitChange()
		},
	})
	if err != nil {
		return Account{}, err
	}
	return s.saveAuthorizedAccount(loginCtx, prov, tok, label, existingAccountID)
}

// ImportToken 手动导入 Token / RefreshToken 并完成校验与保存。
func (s *Service) ImportToken(ctx context.Context, platform Platform, label string, tok SecretToken, existingAccountID string) (Account, error) {
	prov, ok := s.providers[platform]
	if !ok {
		return Account{}, fmt.Errorf("不支持的平台: %s", platform)
	}
	tok.AccessToken = strings.TrimSpace(tok.AccessToken)
	tok.RefreshToken = strings.TrimSpace(tok.RefreshToken)
	tok.DeviceID = strings.TrimSpace(tok.DeviceID)
	tok.UID = strings.TrimSpace(tok.UID)
	if tok.AccessToken == "" && tok.RefreshToken == "" {
		return Account{}, errors.New("AccessToken 和 RefreshToken 不能同时为空")
	}

	valCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	validated, err := prov.ValidateToken(valCtx, tok)
	if err != nil {
		return Account{}, err
	}
	return s.saveAuthorizedAccount(valCtx, prov, validated, label, existingAccountID)
}

func (s *Service) saveAuthorizedAccount(ctx context.Context, prov Provider, tok SecretToken, label, existingID string) (Account, error) {
	now := s.now()
	var acc Account
	if existingID != "" {
		old, _, found := s.storage.GetAccount(existingID)
		if !found {
			return Account{}, errors.New("待重新授权的账号不存在")
		}
		acc = old
	} else {
		acc = Account{
			ID:        uuid.NewString(),
			Platform:  prov.Platform(),
			Enabled:   true,
			CreatedAt: now.Unix(),
		}
	}

	label = strings.TrimSpace(label)
	if label != "" {
		acc.Label = label
	} else if acc.Label == "" {
		switch {
		case tok.ScreenName != "":
			acc.Label = tok.ScreenName
		case tok.UID != "":
			acc.Label = tok.UID
		default:
			acc.Label = fmt.Sprintf("%s-%s", prov.Platform(), acc.ID[:6])
		}
	}
	if tok.UID != "" {
		acc.ExternalID = tok.UID
	}
	if tok.DeviceID != "" {
		acc.DeviceID = tok.DeviceID
	}
	acc.AuthStatus = AuthValid
	acc.TokenExpiresAt = tok.ExpiresAt
	acc.LastError = ""
	acc.UpdatedAt = now.Unix()

	// 顺带拉取当前积分（失败不影响保存）
	if pts, err := prov.QueryPoints(ctx, tok); err == nil && pts.HasPoints {
		acc.LastPoints = pts.Points
		acc.HasPoints = true
	}

	if err := s.storage.UpsertAccount(acc, &tok); err != nil {
		return Account{}, err
	}
	s.emitChange()
	return acc, nil
}

// UpdateAccount 更新账号备注或启用状态。
func (s *Service) UpdateAccount(id, label, deviceID string, enabled *bool) (Account, error) {
	acc, tok, ok := s.storage.GetAccount(id)
	if !ok {
		return Account{}, errors.New("账号不存在")
	}
	if label = strings.TrimSpace(label); label != "" {
		acc.Label = label
	}
	var tokPtr *SecretToken
	if deviceID = strings.TrimSpace(deviceID); deviceID != "" && deviceID != acc.DeviceID {
		acc.DeviceID = deviceID
		tok.DeviceID = deviceID
		tokPtr = &tok
	}
	if enabled != nil {
		acc.Enabled = *enabled
	}
	acc.UpdatedAt = s.now().Unix()
	if err := s.storage.UpsertAccount(acc, tokPtr); err != nil {
		return Account{}, err
	}
	s.emitChange()
	return acc, nil
}

// DeleteAccount 删除指定账号及加密凭证。
func (s *Service) DeleteAccount(id string) error {
	if err := s.storage.DeleteAccount(id); err != nil {
		return err
	}
	s.emitChange()
	return nil
}

// CheckinAccount 执行单个账号签到（含并发防重入、重试和 Token 更新落盘）。
func (s *Service) CheckinAccount(ctx context.Context, id string, trigger TriggerType) (CheckinRecord, error) {
	acc, tok, ok := s.storage.GetAccount(id)
	if !ok {
		return CheckinRecord{}, errors.New("账号不存在")
	}
	prov, ok := s.providers[acc.Platform]
	if !ok {
		return CheckinRecord{}, fmt.Errorf("未注册平台 Provider: %s", acc.Platform)
	}

	s.mu.Lock()
	if s.busyAccounts[id] {
		s.mu.Unlock()
		return CheckinRecord{}, errors.New("该账号正在执行签到，请稍候")
	}
	s.busyAccounts[id] = true
	s.mu.Unlock()
	s.emitChange()

	defer func() {
		s.mu.Lock()
		delete(s.busyAccounts, id)
		s.mu.Unlock()
		s.emitChange()
	}()

	settings := s.storage.Settings()
	maxRetries := settings.MaxRetries
	if trigger == TriggerManual {
		maxRetries = 1
	}

	start := s.now()
	var outcome CheckinOutcome
	var tokenUpdated bool
	var callErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(attempt) * 2 * time.Second
			if err := s.sleep(ctx, backoff); err != nil {
				callErr = err
				break
			}
		}
		outcome, callErr = prov.Checkin(ctx, tok)
		if outcome.TokenUpdated {
			tokenUpdated = true
			tok = outcome.UpdatedToken
			acc.TokenExpiresAt = tok.ExpiresAt
			if tok.UID != "" {
				acc.ExternalID = tok.UID
			}
			if tok.DeviceID != "" {
				acc.DeviceID = tok.DeviceID
			}
		}
		if callErr == nil && (outcome.Status == StatusOK || outcome.Status == StatusAlready || outcome.Status == StatusAuthExpired) {
			break
		}
		if errors.Is(callErr, ErrAuthExpired) || outcome.AuthExpired {
			outcome.Status = StatusAuthExpired
			if outcome.Message == "" && callErr != nil {
				outcome.Message = callErr.Error()
			}
			break
		}
		if outcome.NoRetry {
			break
		}
	}

	finish := s.now()
	today := TodayDate(finish)
	pointsBefore := acc.LastPoints

	status := outcome.Status
	msg := outcome.Message
	if callErr != nil && status == "" {
		if errors.Is(callErr, ErrAuthExpired) {
			status = StatusAuthExpired
		} else {
			status = StatusError
		}
		msg = callErr.Error()
	}
	if status == "" {
		status = StatusError
		if msg == "" {
			msg = "签到未返回明确结果"
		}
	}

	acc.LastCheckinAt = finish.Unix()
	acc.LastCheckinStatus = status
	acc.LastMessage = s.storage.Sanitize(msg)
	acc.UpdatedAt = finish.Unix()

	switch status {
	case StatusOK, StatusAlready:
		acc.LastCheckinDate = today
		acc.AuthStatus = evalAuthStatus(Account{AuthStatus: AuthValid, TokenExpiresAt: tok.ExpiresAt}, finish)
		acc.LastError = ""
		if outcome.Delta > 0 {
			acc.LastDelta = outcome.Delta
		}
		if outcome.StreakDays > 0 {
			acc.LastStreakDays = outcome.StreakDays
		}
		if outcome.HasPoints {
			acc.LastPoints = outcome.Points
			acc.HasPoints = true
		}
	case StatusAuthExpired:
		acc.AuthStatus = AuthExpired
		acc.LastError = s.storage.Sanitize(msg)
	default:
		acc.LastError = s.storage.Sanitize(msg)
	}

	var tokPtr *SecretToken
	if tokenUpdated {
		tokPtr = &tok
	}
	_ = s.storage.UpsertAccount(acc, tokPtr)

	rec := CheckinRecord{
		ID:           uuid.NewString(),
		AccountID:    acc.ID,
		Platform:     acc.Platform,
		AccountLabel: acc.Label,
		Trigger:      trigger,
		Status:       status,
		PointsBefore: pointsBefore,
		PointsAfter:  acc.LastPoints,
		HasPoints:    acc.HasPoints,
		Delta:        outcome.Delta,
		StreakDays:   outcome.StreakDays,
		Message:      msg,
		DurationMs:   finish.Sub(start).Milliseconds(),
		CreatedAt:    finish.Unix(),
	}
	_ = s.storage.AppendLog(rec)

	// 凭证失效时在非 off 模式下立即单独告警
	if status == StatusAuthExpired && settings.ToastMode != ToastOff {
		if n := s.getNotifier(); n != nil {
			n.NotifyAuthAlert(acc, rec.Message)
		}
	}
	return rec, nil
}

// CheckinAll 执行所有启用账号的签到。onlyPending 为 true 时跳过今日已签账号。
func (s *Service) CheckinAll(ctx context.Context, trigger TriggerType, onlyPending bool) (RunSummary, error) {
	s.mu.Lock()
	if s.busyAll {
		s.mu.Unlock()
		return RunSummary{}, errors.New("已有全量签到任务正在运行")
	}
	s.busyAll = true
	s.mu.Unlock()
	s.emitChange()

	defer func() {
		s.mu.Lock()
		s.busyAll = false
		s.mu.Unlock()
		s.emitChange()
	}()

	settings, accounts, _ := s.storage.Snapshot()
	today := TodayDate(s.now())
	targets := make([]Account, 0, len(accounts))
	for _, a := range accounts {
		if !a.Enabled {
			continue
		}
		if onlyPending && a.LastCheckinDate == today && (a.LastCheckinStatus == StatusOK || a.LastCheckinStatus == StatusAlready) {
			continue
		}
		targets = append(targets, a)
	}

	summary := RunSummary{
		Trigger: trigger,
		Total:   len(targets),
		Records: make([]CheckinRecord, 0, len(targets)),
	}
	for _, a := range targets {
		if ctx.Err() != nil {
			break
		}
		rec, err := s.CheckinAccount(ctx, a.ID, trigger)
		if err != nil {
			summary.Failed++
			continue
		}
		summary.Records = append(summary.Records, rec)
		switch rec.Status {
		case StatusOK:
			summary.OK++
		case StatusAlready:
			summary.Already++
		case StatusAuthExpired:
			summary.AuthExpired++
		default:
			summary.Failed++
		}
	}

	// 自动或补签时按设置触发汇总通知
	if (trigger == TriggerAuto || trigger == TriggerCatchup) && summary.Total > 0 {
		s.dispatchSummaryNotification(settings.ToastMode, summary)
	} else if trigger == TriggerManual && summary.Total > 0 && settings.ToastMode == ToastSummary {
		s.dispatchSummaryNotification(settings.ToastMode, summary)
	}
	return summary, nil
}

func (s *Service) dispatchSummaryNotification(mode ToastMode, summary RunSummary) {
	n := s.getNotifier()
	if n == nil || mode == ToastOff {
		return
	}
	if mode == ToastErrorOnly && summary.Failed == 0 && summary.AuthExpired == 0 {
		return
	}
	n.NotifySummary(summary)
}

// TestToast 触发一条测试桌面弹窗。
func (s *Service) TestToast() error {
	n := s.getNotifier()
	if n == nil {
		return errors.New("当前运行环境不支持桌面弹窗")
	}
	n.NotifyInfo("CheckinPulse 测试通知", "桌面弹窗通知工作正常。")
	return nil
}

// Command 统一处理前端 Command 请求（JSON 字符串反序列化后调用）。
func (s *Service) Command(ctx context.Context, q Request) (any, error) {
	switch q.Op {
	case "checkin-all":
		return s.CheckinAll(ctx, TriggerManual, false)
	case "checkin-one":
		if q.ID == "" {
			return nil, errors.New("缺少账号 ID")
		}
		return s.CheckinAccount(ctx, q.ID, TriggerManual)
	case "login-oauth":
		return s.LoginOAuth(ctx, q.Platform, q.Label, q.DeviceID, q.ID)
	case "cancel-login":
		s.CancelLogin()
		return map[string]any{"ok": true}, nil
	case "import-token":
		tok := SecretToken{
			AccessToken:  q.AccessToken,
			RefreshToken: q.RefreshToken,
			DeviceID:     q.DeviceID,
			Domain:       q.Domain,
			UID:          q.UID,
			ExpiresAt:    q.ExpiresAt,
		}
		return s.ImportToken(ctx, q.Platform, q.Label, tok, q.ID)
	case "update-account":
		if q.ID == "" {
			return nil, errors.New("缺少账号 ID")
		}
		return s.UpdateAccount(q.ID, q.Label, q.DeviceID, q.Enabled)
	case "delete-account":
		if q.ID == "" {
			return nil, errors.New("缺少账号 ID")
		}
		if err := s.DeleteAccount(q.ID); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "save-settings":
		if q.Settings == nil {
			return nil, errors.New("缺少设置内容")
		}
		return s.UpdateSettings(*q.Settings)
	case "test-toast":
		if err := s.TestToast(); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	default:
		return nil, fmt.Errorf("不支持的操作: %s", q.Op)
	}
}

package core

import (
	"context"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Scheduler 负责每日定时签到（叠加随机延迟）与开机/休眠唤醒自动补签。
type Scheduler struct {
	svc *Service

	mu          sync.Mutex
	rng         *rand.Rand
	nextRun     time.Time
	lastRanDate string
	cancel      context.CancelFunc
	reschedCh   chan struct{}
}

func newScheduler(svc *Service) *Scheduler {
	return &Scheduler{
		svc:       svc,
		rng:       rand.New(rand.NewSource(time.Now().UnixNano())),
		reschedCh: make(chan struct{}, 1),
	}
}

// Start 启动后台调度循环；启动后立即评估是否需要开机补签。
func (sc *Scheduler) Start(ctx context.Context) {
	sc.mu.Lock()
	if sc.cancel != nil {
		sc.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	sc.cancel = cancel
	sc.mu.Unlock()

	go sc.loop(runCtx)
}

// Stop 停止后台调度循环。
func (sc *Scheduler) Stop() {
	sc.mu.Lock()
	cancel := sc.cancel
	sc.cancel = nil
	sc.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Reschedule 在设置修改后重新计算下次触发时间。
func (sc *Scheduler) Reschedule() {
	select {
	case sc.reschedCh <- struct{}{}:
	default:
	}
}

// NextRun 返回当前计划的下次自动签到时间。
func (sc *Scheduler) NextRun() time.Time {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.nextRun
}

func (sc *Scheduler) setNextRun(t time.Time) {
	sc.mu.Lock()
	sc.nextRun = t
	sc.mu.Unlock()
}

func parseScheduleTime(hhmm string) (int, int) {
	parts := strings.Split(hhmm, ":")
	if len(parts) != 2 {
		return 8, 30
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 8, 30
	}
	return h, m
}

func (sc *Scheduler) computeNextRun(now time.Time, cfg Settings, lastRanDate string) time.Time {
	local := now.In(time.Local)
	h, m := parseScheduleTime(cfg.ScheduleTime)
	baseToday := time.Date(local.Year(), local.Month(), local.Day(), h, m, 0, 0, local.Location())
	today := TodayDate(local)

	delay := 0
	if cfg.RandomDelayMin > 0 {
		sc.mu.Lock()
		delay = sc.rng.Intn(cfg.RandomDelayMin + 1)
		sc.mu.Unlock()
	}
	candidate := baseToday.Add(time.Duration(delay) * time.Minute)
	if lastRanDate == today || !candidate.After(local) {
		tomorrow := baseToday.AddDate(0, 0, 1)
		return tomorrow.Add(time.Duration(delay) * time.Minute)
	}
	return candidate
}

// needsCatchup 判断在 now 时刻是否应执行当日漏签补签。
func (sc *Scheduler) needsCatchup(now time.Time, cfg Settings, accounts []Account) bool {
	if !cfg.CatchupOnWake {
		return false
	}
	local := now.In(time.Local)
	h, m := parseScheduleTime(cfg.ScheduleTime)
	baseToday := time.Date(local.Year(), local.Month(), local.Day(), h, m, 0, 0, local.Location())
	if local.Before(baseToday) {
		return false
	}
	today := TodayDate(local)
	for _, a := range accounts {
		if !a.Enabled {
			continue
		}
		if a.LastCheckinDate != today || (a.LastCheckinStatus != StatusOK && a.LastCheckinStatus != StatusAlready) {
			return true
		}
	}
	return false
}

// EvaluateTick 执行单次调度检查（便于单元测试直接驱动，无需真实等待）。
func (sc *Scheduler) EvaluateTick(ctx context.Context, now time.Time) bool {
	cfg, accounts, _ := sc.svc.storage.Snapshot()
	today := TodayDate(now)

	sc.mu.Lock()
	next := sc.nextRun
	lastDate := sc.lastRanDate
	sc.mu.Unlock()

	if next.IsZero() {
		next = sc.computeNextRun(now, cfg, lastDate)
		sc.setNextRun(next)
	}

	// 定时点到达
	if !now.Before(next) && lastDate != today {
		sc.mu.Lock()
		sc.lastRanDate = today
		sc.mu.Unlock()
		_, _ = sc.svc.CheckinAll(ctx, TriggerAuto, true)
		sc.setNextRun(sc.computeNextRun(sc.svc.now(), cfg, today))
		sc.svc.emitChange()
		return true
	}

	// 开机/休眠唤醒补签
	if sc.needsCatchup(now, cfg, accounts) && lastDate != today {
		sc.mu.Lock()
		sc.lastRanDate = today
		sc.mu.Unlock()
		_, _ = sc.svc.CheckinAll(ctx, TriggerCatchup, true)
		sc.setNextRun(sc.computeNextRun(sc.svc.now(), cfg, today))
		sc.svc.emitChange()
		return true
	}
	return false
}

func (sc *Scheduler) loop(ctx context.Context) {
	// 启动时先计算下次时间；如开启了开机补签且今天已过计划时间，延迟 5 秒后自动检查
	cfg, accounts, _ := sc.svc.storage.Snapshot()
	now := sc.svc.now()
	next := sc.computeNextRun(now, cfg, "")
	sc.setNextRun(next)
	sc.svc.emitChange()

	if sc.needsCatchup(now, cfg, accounts) {
		if err := sc.svc.sleep(ctx, 5*time.Second); err == nil {
			sc.mu.Lock()
			sc.lastRanDate = TodayDate(sc.svc.now())
			sc.mu.Unlock()
			_, _ = sc.svc.CheckinAll(ctx, TriggerCatchup, true)
			sc.setNextRun(sc.computeNextRun(sc.svc.now(), sc.svc.storage.Settings(), TodayDate(sc.svc.now())))
			sc.svc.emitChange()
		}
	}

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sc.reschedCh:
			cfg := sc.svc.storage.Settings()
			sc.mu.Lock()
			lastDate := sc.lastRanDate
			sc.mu.Unlock()
			sc.setNextRun(sc.computeNextRun(sc.svc.now(), cfg, lastDate))
			sc.svc.emitChange()
		case <-ticker.C:
			sc.EvaluateTick(ctx, sc.svc.now())
		}
	}
}

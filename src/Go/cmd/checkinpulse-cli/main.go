package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"checkinpulse/internal/core"
	"checkinpulse/internal/trae"
	"checkinpulse/internal/workbuddy"
)

var version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	st, err := core.OpenStorage("", core.DefaultCipher())
	if err != nil {
		fmt.Fprintf(os.Stderr, "打开本地存储失败: %v\n", err)
		os.Exit(1)
	}
	svc := core.NewService(core.ServiceOptions{
		Version: version,
		Storage: st,
		Providers: map[core.Platform]core.Provider{
			core.PlatformWorkBuddy: workbuddy.NewProvider(),
			core.PlatformTrae:      trae.NewProvider(),
		},
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch os.Args[1] {
	case "status":
		snap := svc.State()
		fmt.Printf("数据目录: %s\n", snap.DataDir)
		fmt.Printf("今日日期: %s | 已完成: %d/%d | 累计积分: %g\n\n", snap.Today, snap.DoneToday, snap.EnabledTotal, snap.TotalPoints)
		if len(snap.Accounts) == 0 {
			fmt.Println("暂无账号，可使用 `checkinpulse-cli login --platform workbuddy|trae` 添加。")
			return
		}
		for _, a := range snap.Accounts {
			state := "未签到"
			if a.LastCheckinDate == snap.Today && (a.LastCheckinStatus == core.StatusOK || a.LastCheckinStatus == core.StatusAlready) {
				state = "今日已签"
			} else if a.AuthStatus == core.AuthExpired {
				state = "凭证过期"
			}
			pts := "-"
			if a.HasPoints {
				pts = fmt.Sprintf("%g", a.LastPoints)
			}
			fmt.Printf("[%s] %-14s id=%s 启用=%v 状态=%s 积分=%s 备注=%s\n",
				a.Platform, a.Label, a.ID[:8], a.Enabled, state, pts, a.LastMessage)
		}

	case "login":
		fs := flag.NewFlagSet("login", flag.ExitOnError)
		platform := fs.String("platform", "", "平台: workbuddy 或 trae")
		label := fs.String("label", "", "账号备注名称")
		deviceID := fs.String("device-id", "", "Trae 专属 15~16 位十进制设备号（可选）")
		_ = fs.Parse(os.Args[2:])
		p := core.Platform(strings.ToLower(strings.TrimSpace(*platform)))
		if p != core.PlatformWorkBuddy && p != core.PlatformTrae {
			fmt.Fprintln(os.Stderr, "请指定 --platform workbuddy 或 --platform trae")
			os.Exit(1)
		}
		fmt.Printf("正在启动 %s 浏览器 OAuth 登录，请在打开的浏览器中完成授权...\n", p)
		acc, err := svc.LoginOAuth(ctx, p, *label, *deviceID, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "登录失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("登录成功: %s (id=%s, 积分=%g)\n", acc.Label, acc.ID, acc.LastPoints)

	case "checkin":
		fs := flag.NewFlagSet("checkin", flag.ExitOnError)
		accountID := fs.String("account", "", "仅签到指定账号 ID（留空表示全部启用账号）")
		_ = fs.Parse(os.Args[2:])
		if strings.TrimSpace(*accountID) != "" {
			rec, err := svc.CheckinAccount(ctx, strings.TrimSpace(*accountID), core.TriggerManual)
			if err != nil {
				fmt.Fprintf(os.Stderr, "签到失败: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("[%s] %s -> %s (%s) 积分=%g\n", rec.Platform, rec.AccountLabel, rec.Status, rec.Message, rec.PointsAfter)
			return
		}
		summary, err := svc.CheckinAll(ctx, core.TriggerManual, false)
		if err != nil {
			fmt.Fprintf(os.Stderr, "批量签到失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("签到汇总: 总计 %d | 成功 %d | 已签 %d | 失效 %d | 失败 %d\n",
			summary.Total, summary.OK, summary.Already, summary.AuthExpired, summary.Failed)
		for _, rec := range summary.Records {
			fmt.Printf("  - [%s] %s: %s (%s)\n", rec.Platform, rec.AccountLabel, rec.Status, rec.Message)
		}

	default:
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("CheckinPulse CLI 用法:")
	fmt.Println("  checkinpulse-cli status")
	fmt.Println("  checkinpulse-cli login --platform workbuddy|trae [--label 备注] [--device-id 15-16位设备号]")
	fmt.Println("  checkinpulse-cli checkin [--account <id>]")
}

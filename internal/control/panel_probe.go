package control

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/nekopass/nekopass/internal/probe"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/telegram"
)

// One sampler serves the admin dashboard and Telegram, independently of whether
// the bot is enabled. Requests never start additional sampling goroutines.
func (s *Server) RunPanelProbe(ctx context.Context) {
	sampler := probe.NewSampler()
	var disk diskAlarm
	for ctx.Err() == nil {
		sample := sampler.Sample(&pb.NodeConfig{DiskPath: "/"})
		s.panelProbe.Store(sample)
		if sample != nil && sample.DiskReady {
			if level := disk.observe(time.Now(), sample.DiskUsed, sample.DiskTotal); level > 0 {
				s.alertPanelDisk(ctx, level, sample.DiskUsed, sample.DiskTotal)
			}
		}
		if !telegramWait(ctx, 5*time.Second) {
			return
		}
	}
}

// A full disk stops PostgreSQL, which can then stay in recovery for hours, so
// warn while there is still room to act.
const (
	diskWarnPercent     = 90
	diskCriticalPercent = 95
	diskRearmPercent    = 85
	diskAlertInterval   = time.Hour
)

// diskAlarm decides when panel disk usage is worth an alert. A level alerts
// when usage reaches it, then stays quiet until usage falls below
// diskRearmPercent, and never alerts twice within diskAlertInterval.
type diskAlarm struct {
	alerted int               // highest level reported since usage last fell below diskRearmPercent
	last    map[int]time.Time // previous alert per level
}

// observe returns the level (percent) to alert for this sample, or 0.
func (a *diskAlarm) observe(now time.Time, used, total int64) int {
	if total <= 0 {
		return 0
	}
	percent := float64(used) * 100 / float64(total)
	if percent < diskRearmPercent {
		a.alerted = 0
		return 0
	}
	level := 0
	if percent >= diskCriticalPercent {
		level = diskCriticalPercent
	} else if percent >= diskWarnPercent {
		level = diskWarnPercent
	}
	if level <= a.alerted || (!a.last[level].IsZero() && now.Sub(a.last[level]) < diskAlertInterval) {
		return 0
	}
	if a.last == nil {
		a.last = map[int]time.Time{}
	}
	// A jump straight to the critical level also covers the lower one.
	for _, l := range []int{diskWarnPercent, diskCriticalPercent} {
		if l <= level {
			a.last[l] = now
		}
	}
	a.alerted = level
	return level
}

// panelAlertSettings is the Telegram configuration last read from the
// database. Panel alerts use it because they matter most when PostgreSQL
// cannot answer.
type panelAlertSettings struct {
	telegram telegram.Config
	siteName string
}

func (s *Server) alertPanelDisk(ctx context.Context, level int, used, total int64) {
	percent := float64(used) * 100 / float64(total)
	slog.Warn("panel disk almost full", "used_percent", fmt.Sprintf("%.1f", percent), "used_bytes", used, "total_bytes", total, "threshold_percent", level)
	settings := s.alertSettings.Load()
	if settings == nil {
		return
	}
	cfg := settings.telegram
	if !cfg.Enabled || cfg.Token == "" || len(cfg.NotificationChatIDs) == 0 {
		return
	}
	title := "⚠️ 面板磁盘空间不足"
	if level >= diskCriticalPercent {
		title = "🚨 面板磁盘即将写满"
	}
	text := fmt.Sprintf("<b>%s</b>\n━━━━━━━━━━━━━━\n站点  %s\n磁盘  %s / %s · %.1f%%\n时间  %s (UTC+8)\n━━━━━━━━━━━━━━\n磁盘写满后 PostgreSQL 将无法写入，甚至无法启动。请尽快清理旧备份、日志或扩容磁盘。", title, tgText(settings.siteName), tgBytes(used), tgBytes(total), percent, time.Now().In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02 15:04:05"))
	// Sent directly rather than queued in telegram_deliveries: the database may
	// be what is running out of space.
	send, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	api := s.telegramFactory(cfg.Token)
	for _, chat := range cfg.NotificationChatIDs {
		// Client errors never include the bot token.
		if err := api.Send(send, chat, text, nil); err != nil {
			slog.Warn("panel disk alert not delivered", "chat_id", chat, "error", err)
			if send.Err() != nil {
				return
			}
		}
	}
}

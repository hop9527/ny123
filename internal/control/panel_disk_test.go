package control

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/nekopass/nekopass/internal/telegram"
)

func TestDiskAlarmLevelsRearmAndHourlyLimit(t *testing.T) {
	var a diskAlarm
	start := time.Unix(1000, 0)
	for _, step := range []struct {
		minute     int
		used, want int64
		why        string
	}{
		{0, 800, 0, "80% is fine"},
		{1, 880, 0, "88% is below the first level"},
		{2, 900, 90, "reaching 90% alerts"},
		{3, 920, 0, "staying above does not repeat"},
		{4, 870, 0, "dipping above the re-arm point does not re-arm"},
		{5, 910, 0, "so crossing 90% again stays quiet"},
		{6, 950, 95, "95% alerts on its own"},
		{7, 990, 0, "staying above 95% does not repeat"},
		{8, 840, 0, "below 85% re-arms"},
		{9, 960, 0, "re-armed, but 95% alerted within the hour"},
		{67, 960, 95, "an hour later it alerts again"},
		{68, 800, 0, "re-arm"},
		{200, 970, 95, "a jump to 95% alerts once"},
		{201, 920, 0, "and covers 90%"},
		{300, 800, 0, "re-arm"},
		{301, 905, 90, "90% alerts after re-arming"},
		{302, 800, 0, "re-arm"},
		{303, 905, 0, "but not twice within an hour"},
		{362, 905, 90, "an hour later it may"},
	} {
		if got := a.observe(start.Add(time.Duration(step.minute)*time.Minute), step.used, 1000); int64(got) != step.want {
			t.Fatalf("minute %d at %d‰: alert %d, want %d (%s)", step.minute, step.used, got, step.want, step.why)
		}
	}
	if a.observe(start.Add(1000*time.Minute), 990, 0) != 0 {
		t.Fatal("alerted without a disk size")
	}
}

// The alert must not need PostgreSQL: it uses the Telegram settings last read.
func TestPanelDiskAlertSendsTelegramWithoutDatabase(t *testing.T) {
	out := captureLog(t)
	s := New(nil)
	api := &fakeTelegram{}
	s.telegramFactory = func(string) telegram.API { return api }
	s.alertPanelDisk(context.Background(), 95, 960<<20, 1000<<20)
	if len(api.texts) != 0 || !strings.Contains(out.String(), "panel disk almost full") || !strings.Contains(out.String(), "used_percent=96.0") {
		t.Fatalf("without Telegram settings the alert must only be logged; sent %d:\n%s", len(api.texts), out.String())
	}
	cfg := telegramFixtureConfig()
	s.alertSettings.Store(&panelAlertSettings{telegram: cfg, siteName: "<fixture>"})
	s.alertPanelDisk(context.Background(), 95, 960<<20, 1000<<20)
	if !slices.Equal(api.chats, cfg.NotificationChatIDs) {
		t.Fatalf("alert sent to %v, want %v", api.chats, cfg.NotificationChatIDs)
	}
	for _, want := range []string{"面板磁盘即将写满", "96.0%", "&lt;fixture&gt;"} {
		if !strings.Contains(api.texts[0], want) {
			t.Fatalf("alert lacks %q:\n%s", want, api.texts[0])
		}
	}
	cfg.Enabled = false
	s.alertSettings.Store(&panelAlertSettings{telegram: cfg})
	s.alertPanelDisk(context.Background(), 90, 900, 1000)
	if len(api.texts) != 2 {
		t.Fatal("alert sent while Telegram is disabled")
	}
}

func TestTelegramBotKeepsSettingsForPanelAlerts(t *testing.T) {
	captureLog(t)
	settings := defaultSettings()
	settings.Telegram = telegramFixtureConfig()
	settings.SiteName = "fixture-panel"
	data, _ := json.Marshal(settings)
	p := fakePostgres(t, nil, func(query string) []pgproto3.BackendMessage {
		if !strings.Contains(query, "FROM site_settings") {
			return []pgproto3.BackendMessage{&pgproto3.ErrorResponse{Severity: "ERROR", Code: "0A000", Message: "not served by this fixture"}}
		}
		return []pgproto3.BackendMessage{
			&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
				{Name: []byte("config"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1},
				{Name: []byte("telegram_generation"), DataTypeOID: 20, DataTypeSize: 8, TypeModifier: -1},
			}},
			&pgproto3.DataRow{Values: [][]byte{data, []byte("3")}},
			&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")},
		}
	})
	s := New(p)
	s.telegramFactory = func(string) telegram.API { return &fakeTelegram{} }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.RunTelegramBot(ctx) }()
	for deadline := time.Now().Add(5 * time.Second); s.alertSettings.Load() == nil && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	got := s.alertSettings.Load()
	if got == nil || !got.telegram.Enabled || got.telegram.Token == "" || got.siteName != "fixture-panel" || !slices.Equal(got.telegram.NotificationChatIDs, []int64{-100123, 43}) {
		t.Fatalf("settings kept for alerts: %+v", got)
	}
}

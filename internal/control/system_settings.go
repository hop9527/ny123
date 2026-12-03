package control

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/nekopass/nekopass/internal/networkpolicy"
	"github.com/nekopass/nekopass/internal/registration"
	"github.com/nekopass/nekopass/internal/release"
	"github.com/nekopass/nekopass/internal/store"
	"github.com/nekopass/nekopass/internal/telegram"
)

type SystemSettings struct {
	Telegram                      telegram.Config   `json:"telegram"`
	ForceInvite                   bool              `json:"force_invite"`
	TermsURL                      string            `json:"terms_url"`
	PrivacyURL                    string            `json:"privacy_url"`
	RegistrationEmailVerification bool              `json:"registration_email_verification"`
	RegistrationEnabled           bool              `json:"registration_enabled"`
	CaptchaMode                   string            `json:"captcha_mode"`
	SMTP                          registration.SMTP `json:"smtp"`
	ReferralEnabled               bool              `json:"referral_enabled"`
	ReferralMode                  string            `json:"referral_mode"`
	ReferralRate                  string            `json:"referral_rate"`
	ProxyTrustedCIDRs             []string          `json:"proxy_trusted_cidrs"`
	ProxyNyanpassCompat           bool              `json:"proxy_nyanpass_compat"`
	TargetDenyCIDRs               []string          `json:"target_deny_cidrs"`
	SiteName                      string            `json:"site_name"`
	CopyrightNumber               string            `json:"copyright_number"`
	PanelURL                      string            `json:"panel_url"`
	AgentHost                     string            `json:"agent_host"`
	AgentPort                     int               `json:"agent_port"`
	AgentTransport                string            `json:"agent_transport"`
	InstallerURL                  string            `json:"installer_url"`
	ReleaseBaseURL                string            `json:"release_base_url"`
	AgentVersion                  string            `json:"agent_version"`
	InstallTokenMinutes           int               `json:"install_token_minutes"`
}

func defaultSettings() SystemSettings {
	return SystemSettings{Telegram: telegram.DefaultConfig(), RegistrationEmailVerification: true, CaptchaMode: "image", SMTP: registration.SMTP{Port: 587, Security: "starttls"}, ReferralMode: "first", ReferralRate: "15", ProxyTrustedCIDRs: []string{}, TargetDenyCIDRs: networkpolicy.Defaults(), SiteName: "Nekopass", AgentPort: 9443, AgentTransport: "tls", AgentVersion: "latest", InstallerURL: "auto", ReleaseBaseURL: "auto", InstallTokenMinutes: 30}
}
func (s *Server) readSettings(ctx context.Context) (SystemSettings, error) {
	return readSystemSettings(ctx, s.Pool)
}
func readSystemSettings(ctx context.Context, query interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (SystemSettings, error) {
	v := defaultSettings()
	var data []byte
	e := query.QueryRow(ctx, "SELECT config,telegram_generation FROM site_settings WHERE id=1").Scan(&data, &v.Telegram.Generation)
	if e != nil {
		return v, e
	}
	e = json.Unmarshal(data, &v)
	useSourceDownloadDefaults(&v)
	return v, e
}

// Migrate only the two former built-in defaults. User-hosted mirrors keep their URLs.
func useSourceDownloadDefaults(v *SystemSettings) {
	if v.InstallerURL == release.LegacyInstallerURL {
		v.InstallerURL = "auto"
	}
	if strings.TrimSuffix(v.ReleaseBaseURL, "/") == release.LegacyDownloadBase {
		v.ReleaseBaseURL = "auto"
	}
}
func hashOK(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, e := hex.DecodeString(v)
	return e == nil
}
func httpsURL(raw string, originOnly bool) bool {
	u, e := url.Parse(raw)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && !strings.ContainsAny(raw, "\r\n\x00") && (!originOnly || (u.Path == "" || u.Path == "/") && u.RawQuery == "")
}

var releaseVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func validateSettings(v SystemSettings) error {
	if err := v.Telegram.Normalize(); err != nil {
		return err
	}
	if v.ForceInvite && !v.ReferralEnabled {
		return errors.New("开启强制邀请前须启用邀请返利")
	}
	for _, raw := range []string{v.TermsURL, v.PrivacyURL} {
		if raw != "" && !legalURL(raw) {
			return errors.New("条款地址须为有效 HTTP 或 HTTPS URL")
		}
	}
	if v.CaptchaMode != "off" && v.CaptchaMode != "image" {
		return errors.New("人机验证方式无效")
	}
	if v.ReferralMode != "first" && v.ReferralMode != "recurring" {
		return errors.New("邀请返利类型无效")
	}
	if _, err := referralRate(v.ReferralRate); err != nil {
		return err
	}
	if err := v.SMTP.Validate(v.RegistrationEnabled && v.RegistrationEmailVerification); err != nil {
		return err
	}
	if _, err := networkpolicy.Normalize(v.ProxyTrustedCIDRs, 64); err != nil {
		return err
	}
	if _, err := networkpolicy.Normalize(v.TargetDenyCIDRs, 256); err != nil {
		return err
	}
	if v.AgentTransport != "" && v.AgentTransport != "tls" && v.AgentTransport != "plain" {
		return errors.New("节点直连方式须为 TLS 或明文 HTTP/2")
	}
	if strings.TrimSpace(v.SiteName) == "" || len([]rune(v.SiteName)) > 64 || strings.ContainsAny(v.SiteName, "\r\n\x00") {
		return errors.New("站点名称须为 1–64 字")
	}
	if len([]rune(v.CopyrightNumber)) > 64 || strings.ContainsAny(v.CopyrightNumber, "\r\n\t\x00\u2028\u2029") {
		return errors.New("系统版权编号须为不超过 64 字的单行文本")
	}
	if v.PanelURL != "" && !panelURL(v.PanelURL) {
		return errors.New("面板地址须为 HTTP 或 HTTPS 根地址，可包含端口")
	}
	// The direct endpoint is optional: without a host, nodes connect through
	// the panel URL only.
	if v.AgentHost != "" && !ValidTarget(v.AgentHost) {
		return errors.New("节点直连地址须为域名或 IP，不含协议和端口")
	}
	if v.AgentPort < 1 || v.AgentPort > 65535 || v.InstallTokenMinutes < 5 || v.InstallTokenMinutes > 1440 {
		return errors.New("端口或安装凭证有效期超出范围")
	}
	for _, raw := range []string{v.InstallerURL, v.ReleaseBaseURL} {
		if raw != "" && raw != "auto" && (!httpsURL(raw, false) || len(raw) > 2048) {
			return errors.New("下载地址须为有效 HTTPS 地址")
		}
	}
	if v.ReleaseBaseURL != "" {
		u, _ := url.Parse(v.ReleaseBaseURL)
		if u.RawQuery != "" {
			return errors.New("版本下载根地址不能包含查询参数")
		}
	}
	if !releaseVersion.MatchString(v.AgentVersion) || strings.Contains(v.AgentVersion, "..") {
		return errors.New("版本号格式无效")
	}
	return nil
}

// Resolve automatic URLs when issuing the command, so a saved settings form
// never pins future installations to the commit that happened to be running.
func (s *Server) resolveNodeDownloads(v *SystemSettings, r *http.Request) error {
	useSourceDownloadDefaults(v)
	if v.InstallerURL != "auto" && v.ReleaseBaseURL != "auto" {
		return nil
	}
	if !release.ValidCommit(release.Version) {
		return errors.New("请先从 hop9527/ny123 部署面板和节点下载文件")
	}
	origin := strings.TrimRight(v.PanelURL, "/")
	if !httpsURL(origin, true) && s.requestHTTPS(r) {
		origin = "https://" + r.Host
	}
	if !httpsURL(origin, true) {
		return errors.New("请在系统设置中填写节点可以访问的 HTTPS 面板地址")
	}
	base := origin + "/downloads/ny123"
	if v.AgentVersion == "latest" {
		v.AgentVersion = release.Version
	}
	if !release.ValidCommit(v.AgentVersion) {
		return errors.New("使用面板下载源时，节点版本须为 latest 或完整提交 SHA")
	}
	if v.InstallerURL == "auto" {
		v.InstallerURL = base + "/" + v.AgentVersion + "/install-agent.sh"
	}
	if v.ReleaseBaseURL == "auto" {
		v.ReleaseBaseURL = base
	}
	return nil
}
func panelURL(raw string) bool {
	return httpsURL(raw, true) || strings.HasPrefix(raw, "http://") && httpsURL("https://"+strings.TrimPrefix(raw, "http://"), true)
}

// The installer accepts these hosts and paths in a panel URL.
var installerPanelURL = regexp.MustCompile(`^https://(\[[0-9a-f:.]+\]|[a-z0-9.-]+)(:[0-9]{1,5})?$`)

// normalizePanelURL lowercases the scheme and host of a panel URL and drops
// trailing slashes; values it cannot parse are returned unchanged for
// validation to refuse.
func normalizePanelURL(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	return u.String()
}

// nodePanelURL is the panel URL node commands use, without a trailing slash:
// nodes download the installer from <panel>/install.sh, then the Agent over
// HTTPS, and connect through the panel URL. It must therefore be an HTTPS
// URL the installer accepts, served by a source build of this panel.
func nodePanelURL(v SystemSettings) (string, error) {
	panel := normalizePanelURL(v.PanelURL)
	if !httpsURL(panel, true) {
		return "", errors.New("请在系统设置中填写节点可以访问的 HTTPS 面板地址")
	}
	if !installerPanelURL.MatchString(panel) {
		return "", errors.New("面板地址只能包含字母、数字、点和连字符，请在系统设置中修改")
	}
	if !release.ValidCommit(release.Version) {
		return "", errors.New("请先从 hop9527/ny123 部署面板和节点下载文件")
	}
	return panel, nil
}
func (s *Server) publicSite(w http.ResponseWriter, r *http.Request) {
	v, e := s.readSettings(r.Context())
	if e != nil {
		fail(w, 503, "暂时无法加载站点设置")
		return
	}
	writeJSON(w, 200, map[string]string{"site_name": v.SiteName, "copyright_number": v.CopyrightNumber})
}
func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	v, e := s.readSettings(r.Context())
	if e != nil {
		s.dbError(w, e)
		return
	}
	var has bool
	if e = s.Pool.QueryRow(r.Context(), "SELECT api_key_hash<>'' AND NOT EXISTS(SELECT 1 FROM nodes WHERE token_hash=api_key_hash) FROM site_settings WHERE id=1").Scan(&has); e != nil {
		s.dbError(w, e)
		return
	}
	status := s.telegramInfo()
	if !v.Telegram.Enabled {
		status = telegramStatus{State: "disabled"}
	}
	writeJSON(w, 200, map[string]any{"settings": v, "api_key_configured": has, "agent_listener": s.agentListenerStatus(), "telegram_status": status})
}
func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	input := struct {
		SystemSettings
		CopyrightNumber *string `json:"copyright_number"`
	}{SystemSettings: defaultSettings()}
	if !decode(w, r, &input) {
		return
	}
	v := input.SystemSettings
	if input.CopyrightNumber != nil {
		v.CopyrightNumber = strings.TrimSpace(*input.CopyrightNumber)
	}
	v.TermsURL = strings.TrimSpace(v.TermsURL)
	if err := v.Telegram.Normalize(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	v.PrivacyURL = strings.TrimSpace(v.PrivacyURL)
	v.SiteName = strings.TrimSpace(v.SiteName)
	v.PanelURL = normalizePanelURL(v.PanelURL)
	v.ReleaseBaseURL = strings.TrimRight(v.ReleaseBaseURL, "/")
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if e := validateSettings(v); e != nil {
		fail(w, 400, e.Error())
		return
	}
	v.ProxyTrustedCIDRs, _ = networkpolicy.Normalize(v.ProxyTrustedCIDRs, 64)
	v.TargetDenyCIDRs, _ = networkpolicy.Normalize(v.TargetDenyCIDRs, 256)
	var previous, plan agentListenPlan
	if s.agentListener != nil {
		old, e := s.readSettings(r.Context())
		if e != nil {
			s.dbError(w, e)
			return
		}
		previous = s.agentListener.current()
		// Replacing an HTTPS proxy with direct HTTP changes the default public
		// port to the actual backend port; explicitly edited NAT ports are retained.
		if old.AgentTransport != "plain" && v.AgentTransport == "plain" && old.AgentPort == v.AgentPort {
			_, port, _ := net.SplitHostPort(previous.address)
			v.AgentPort, _ = strconv.Atoi(port)
		}
		plan, e = s.agentListener.prepare(v)
		if e != nil {
			fail(w, 400, e.Error())
			return
		}
	}
	tx, e := s.Pool.Begin(r.Context())
	if e != nil {
		s.dbError(w, e)
		return
	}
	defer tx.Rollback(r.Context())
	// Older settings forms omit this field. Keep its current value on those updates.
	if input.CopyrightNumber == nil {
		if e = tx.QueryRow(r.Context(), "SELECT COALESCE(config->>'copyright_number', '') FROM site_settings WHERE id=1 FOR UPDATE").Scan(&v.CopyrightNumber); e != nil {
			s.dbError(w, e)
			return
		}
	}
	data, _ := json.Marshal(v)
	if _, e := tx.Exec(r.Context(), "UPDATE site_settings SET telegram_generation=telegram_generation+CASE WHEN config->'telegram' IS DISTINCT FROM $1::jsonb->'telegram' THEN 1 ELSE 0 END,config=$1,updated_at=now() WHERE id=1", data); e != nil {
		s.dbError(w, e)
		return
	}
	if !v.Telegram.Enabled {
		if _, e := tx.Exec(r.Context(), "UPDATE telegram_deliveries SET state='canceled' WHERE state='queued'"); e != nil {
			s.dbError(w, e)
			return
		}
	}
	if e = store.New(tx).BumpRevision(r.Context()); e != nil {
		s.dbError(w, e)
		return
	}
	if s.agentListener != nil {
		pending := plan
		pending.endpoint = previous.endpoint
		if e := s.agentListener.apply(pending); e != nil {
			fail(w, 409, e.Error())
			return
		}
	}
	if e := tx.Commit(r.Context()); e != nil {
		if s.agentListener != nil {
			_ = s.agentListener.apply(previous)
		}
		s.dbError(w, e)
		return
	}
	if s.agentListener != nil {
		_ = s.agentListener.apply(plan)
	}
	writeJSON(w, 200, v)
}
func (s *Server) rotateAPIKey(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	var in struct {
		Key string `json:"key"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Key == "" {
		in.Key = Secret()
	}
	if len(in.Key) < 32 || len(in.Key) > 256 || strings.ContainsAny(in.Key, " \t\r\n\x00") {
		fail(w, 400, "API 密钥须为 32–256 个不含空白的字符")
		return
	}
	tx, e := s.ruleTx(r.Context())
	if e != nil {
		s.dbError(w, e)
		return
	}
	defer tx.Rollback(r.Context())
	var reused bool
	if e := tx.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM nodes WHERE token_hash=$1 OR (join_token_hash=$1 AND join_token_hash<>''))", Hash(in.Key)).Scan(&reused); e != nil {
		s.dbError(w, e)
		return
	}
	if reused {
		fail(w, 400, "管理 API 密钥不能复用节点密钥")
		return
	}
	if _, e := tx.Exec(r.Context(), "UPDATE site_settings SET api_key_hash=$1,api_key_user_id=$2 WHERE id=1", Hash(in.Key), current(r).ID); e != nil {
		s.dbError(w, e)
		return
	}
	if e := tx.Commit(r.Context()); e != nil {
		s.dbError(w, e)
		return
	}
	writeJSON(w, 200, map[string]string{"key": in.Key})
}
func (s *Server) revokeAPIKey(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	if _, e := s.Pool.Exec(r.Context(), "UPDATE site_settings SET api_key_hash='',api_key_user_id=NULL WHERE id=1"); e != nil {
		s.dbError(w, e)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// Revoke the higher-privilege credential before a node edit/delete removes the
// overlap. Otherwise its formerly shared key would become valid again afterward.
func revokeOverlappingAPIKey(ctx context.Context, db store.DBTX) error {
	_, err := db.Exec(ctx, "UPDATE site_settings SET api_key_hash='',api_key_user_id=NULL WHERE id=1 AND api_key_hash<>'' AND EXISTS(SELECT 1 FROM nodes WHERE token_hash=api_key_hash)")
	return err
}

// errCredentialCheckUnavailable marks a credential the database could not
// check, as opposed to one it rejected.
var errCredentialCheckUnavailable = errors.New("credential check unavailable")

func (s *Server) apiKeyUser(r *http.Request) (store.User, error) {
	if !strings.HasPrefix(r.URL.Path, "/api/v1/admin/") {
		return store.User{}, errors.New("management API only")
	}
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if key == r.Header.Get("Authorization") || len(key) < 32 || len(key) > 256 {
		return store.User{}, errors.New("invalid API key")
	}
	var hash string
	var uid *int64
	var reused bool
	if e := s.Pool.QueryRow(r.Context(), "SELECT api_key_hash,api_key_user_id,EXISTS(SELECT 1 FROM nodes WHERE token_hash=api_key_hash) FROM site_settings WHERE id=1").Scan(&hash, &uid, &reused); e != nil {
		return store.User{}, fmt.Errorf("%w: %w", errCredentialCheckUnavailable, e)
	}
	if reused {
		// This snapshot proves the key was shared. Guard against concurrent key
		// rotation, but do not restore validity when the node rotates its token.
		_, _ = s.Pool.Exec(r.Context(), "UPDATE site_settings SET api_key_hash='',api_key_user_id=NULL WHERE id=1 AND api_key_hash=$1", hash)
		return store.User{}, errors.New("management key overlapped a node credential; rotate management key")
	}
	if uid == nil || hash == "" || subtle.ConstantTimeCompare([]byte(hash), []byte(Hash(key))) != 1 {
		return store.User{}, errors.New("invalid API key")
	}
	u, e := s.query.FindUser(r.Context(), *uid)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return store.User{}, fmt.Errorf("%w: %w", errCredentialCheckUnavailable, e)
	}
	if e != nil || !u.Enabled || !u.IsAdmin {
		return store.User{}, errors.New("API key owner inactive")
	}
	return u, nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
func controlInstallServer(v SystemSettings) string {
	scheme := "https://"
	if v.AgentTransport == "plain" {
		scheme = "http://"
	}
	return scheme + net.JoinHostPort(v.AgentHost, strconv.Itoa(v.AgentPort))
}

// upgradeCommand moves an installed node to this panel's commit in place,
// keeping its identity, connection settings and state. The installer
// requires root, so the command needs no sudo.
func upgradeCommand(panel string) string {
	return "bash <(curl -fsSL " + shellQuote(panel+"/install.sh") + ") --upgrade-existing -u " + shellQuote(panel)
}

// nodeInstallCommand answers the node's connect command (see joinCommand):
// every machine that runs it joins the node as a server with its own
// credential. {id} may be any server of the node.
func (s *Server) nodeInstallCommand(w http.ResponseWriter, r *http.Request) {
	s.nodeJoinCommand(w, r, false)
}

func (s *Server) nodeUpgradeCommand(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	id, ok := resourceID(w, r)
	if !ok {
		return
	}
	var bound bool
	err := s.Pool.QueryRow(r.Context(), "SELECT instance_id <> '' FROM nodes WHERE id=$1", id).Scan(&bound)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "节点不存在")
		return
	}
	if err != nil {
		s.dbError(w, err)
		return
	}
	if !bound {
		fail(w, 409, "节点尚未接入，请使用安装命令")
		return
	}
	v, err := s.readSettings(r.Context())
	if err != nil {
		s.dbError(w, err)
		return
	}
	// The upgrade installs this panel's commit from the panel and preserves
	// the node's identity and connection settings, so it never needs the
	// stored node token.
	panel, err := nodePanelURL(v)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"command": upgradeCommand(panel), "version": release.Version})
}
func (s *Server) redeemInstall(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	token := strings.TrimPrefix(auth, "Bearer ")
	if auth == token || !hashOK(token) {
		fail(w, 401, "安装凭证无效")
		return
	}
	var in struct {
		CurrentToken string `json:"current_token"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.CurrentToken) > 256 {
		fail(w, 400, "节点密钥无效")
		return
	}
	ctx := r.Context()
	tx, e := s.Pool.Begin(ctx)
	if e != nil {
		s.dbError(w, e)
		return
	}
	defer tx.Rollback(ctx)
	var id int64
	var data []byte
	e = tx.QueryRow(ctx, "SELECT node_id,config FROM node_install_tickets WHERE token_hash=$1 AND used_at IS NULL AND expires_at>now() FOR UPDATE", Hash(token)).Scan(&id, &data)
	if e != nil {
		if errors.Is(e, pgx.ErrNoRows) {
			fail(w, 401, "安装凭证已使用、已过期或不存在")
		} else {
			s.dbError(w, e)
		}
		return
	}
	var instance, hash, stored string
	if e = tx.QueryRow(ctx, "SELECT instance_id,token_hash,token FROM nodes WHERE id=$1 FOR UPDATE", id).Scan(&instance, &hash, &stored); e != nil {
		s.dbError(w, e)
		return
	}
	nodeToken := stored
	if instance != "" {
		if in.CurrentToken == "" || subtle.ConstantTimeCompare([]byte(Hash(in.CurrentToken)), []byte(hash)) != 1 {
			fail(w, 409, "节点已绑定，请在原节点升级；新服务器请新建节点，勿删除状态文件")
			return
		}
	}
	if nodeToken == "" {
		if in.CurrentToken != "" && subtle.ConstantTimeCompare([]byte(Hash(in.CurrentToken)), []byte(hash)) == 1 {
			nodeToken = in.CurrentToken
		} else {
			nodeToken = Secret()
		}
		if _, e = tx.Exec(ctx, "UPDATE nodes SET token_hash=$2,token=$3 WHERE id=$1", id, Hash(nodeToken), nodeToken); e != nil {
			s.dbError(w, e)
			return
		}
	}
	var v SystemSettings
	if e = json.Unmarshal(data, &v); e != nil {
		s.dbError(w, e)
		return
	}
	if e = s.resolveNodeDownloads(&v, r); e != nil {
		fail(w, 409, e.Error())
		return
	}
	if _, e = tx.Exec(ctx, "UPDATE node_install_tickets SET used_at=now() WHERE token_hash=$1", Hash(token)); e != nil {
		s.dbError(w, e)
		return
	}
	if e = tx.Commit(ctx); e != nil {
		s.dbError(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"node_id": id, "server": controlInstallServer(v), "token": nodeToken, "version": v.AgentVersion, "download_base": v.ReleaseBaseURL})
}

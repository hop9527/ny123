package control

import (
	"context"
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nekopass/nekopass/internal/release"
	"github.com/nekopass/nekopass/internal/store"
)

type pageRoute struct {
	guestOnly bool
	admin     bool
	userID    int64
	nodeID    int64
	serverID  int64
}

// WebFiles serves only the application document at the static root, even if the build is incomplete.
func WebFiles(web fs.FS) http.Handler {
	files := http.NewServeMux()
	files.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, web, "index.html")
	})
	files.Handle("/", http.FileServerFS(web))
	return files
}

func resolvePage(path string) (pageRoute, bool) {
	switch path {
	case "/login", "/register":
		return pageRoute{guestOnly: true}, true
	case "/", "/profile", "/forward_rules", "/node_status", "/tickets", "/referrals", "/shop", "/orders":
		return pageRoute{}, true
	case "/admin", "/admin/announcements", "/admin/users", "/admin/plans", "/admin/nodes", "/admin/node_groups",
		"/admin/node_status", "/admin/orders", "/admin/tickets", "/admin/payment_gateways", "/admin/settings":
		return pageRoute{admin: true}, true
	}
	parts := strings.Split(path, "/")
	if len(parts) == 7 && parts[1] == "admin" && parts[2] == "nodes" && parts[4] == "servers" && parts[6] == "terminal" {
		id, e := strconv.ParseInt(parts[3], 10, 64)
		member, err := strconv.ParseInt(parts[5], 10, 64)
		if e == nil && err == nil && id > 0 && member > 0 && strconv.FormatInt(id, 10) == parts[3] && strconv.FormatInt(member, 10) == parts[5] {
			return pageRoute{admin: true, nodeID: id, serverID: member}, true
		}
	}
	if len(parts) == 5 && parts[1] == "admin" && parts[2] == "nodes" && (parts[4] == "ddns" || parts[4] == "protocols" || parts[4] == "ip-recovery") {
		id, err := strconv.ParseInt(parts[3], 10, 64)
		if err == nil && id > 0 && strconv.FormatInt(id, 10) == parts[3] {
			return pageRoute{admin: true, nodeID: id}, true
		}
	}
	if len(parts) == 5 && parts[1] == "admin" && parts[2] == "users" && parts[4] == "forward_rules" {
		id, e := strconv.ParseInt(parts[3], 10, 64)
		if e == nil && id > 0 && strconv.FormatInt(id, 10) == parts[3] {
			return pageRoute{admin: true, userID: id}, true
		}
	}
	return pageRoute{}, false
}

func safeNext(raw string, isAdmin bool) string {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "\\\r\n") {
		return "/"
	}
	u, e := url.Parse(raw)
	if e != nil || u.IsAbs() || u.Host != "" || u.Opaque != "" || u.Fragment != "" {
		return "/"
	}
	p, ok := resolvePage(u.Path)
	if !ok || p.guestOnly || (p.admin && !isAdmin) {
		return "/"
	}
	return u.RequestURI()
}

var pageErrorTemplate = template.Must(template.New("error").Parse(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{.Code}} · Nekopass</title><style>body{margin:0;background:#0b1322;color:#dce7f7;font:15px system-ui;min-height:100vh;display:grid;place-items:center}.card{max-width:460px;padding:36px;border:1px solid #253650;border-radius:22px;background:#131f32;margin:20px}h1{color:#98c2ff}p{line-height:1.8}a{color:#98c2ff}</style></head><body><main class="card"><h1>{{.Code}}</h1><p>{{.Message}}</p><a href="/">返回主页</a></main></body></html>`))

func pageError(w http.ResponseWriter, r *http.Request, code int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if r.Method != "HEAD" {
		_ = pageErrorTemplate.Execute(w, map[string]any{"Code": code, "Message": message})
	}
}

// Only recognized page URLs can serve the application after server-side access checks.
func (s *Server) pages(static http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET, HEAD")
			pageError(w, r, 405, "此页面不支持该请求方法。")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/downloads/ny123/") {
			commit, file, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/downloads/ny123/"), "/")
			if !release.ValidCommit(commit) {
				http.NotFound(w, r)
				return
			}
			switch file {
			case "install-agent.sh", "SHA256SUMS", "nekopass-agent-linux-amd64", "nekopass-agent-linux-arm64":
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				w.Header().Set("Content-Type", "application/octet-stream")
				_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
				static.ServeHTTP(w, r)
			default:
				http.NotFound(w, r)
			}
			return
		}
		if strings.HasPrefix(r.URL.Path, "/assets/") && !strings.HasSuffix(r.URL.Path, "/") {
			if strings.Contains(r.URL.Path, "..") {
				pageError(w, r, 404, "页面不存在。")
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			static.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/favicon.ico" {
			w.Header().Set("Cache-Control", "public, no-cache")
			w.Header().Set("Content-Type", "image/x-icon")
			static.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/version.json" {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			static.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/openapi.yaml" {
			static.ServeHTTP(w, r)
			return
		}
		path := r.URL.Path
		if path == "/index.html" {
			http.Redirect(w, r, "/", http.StatusPermanentRedirect)
			return
		}
		canonical := strings.TrimSuffix(path, "/")
		if canonical != "" && canonical != path {
			if _, ok := resolvePage(canonical); ok {
				if r.URL.RawQuery != "" {
					canonical += "?" + r.URL.RawQuery
				}
				http.Redirect(w, r, canonical, http.StatusPermanentRedirect)
				return
			}
		}
		route, ok := resolvePage(path)
		if !ok || route.serverID > 0 && r.URL.Query().Has("settings") {
			pageError(w, r, 404, "页面不存在，请检查地址。")
			return
		}
		var user *store.User
		if cookie, e := r.Cookie(s.sessionCookieName(r)); e == nil {
			session, err := s.query.FindSession(r.Context(), Hash(cookie.Value))
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				pageError(w, r, 503, "暂时无法验证登录状态，请稍后重试。")
				return
			}
			u := session.User
			if err == nil && u.Enabled {
				if err = s.renewSessionCookie(w, r, cookie.Value, session.CookieRenewedAt); err != nil {
					pageError(w, r, 503, "暂时无法续期登录状态，请稍后重试。")
					return
				}
				user = &u
			}
		}
		if route.guestOnly {
			if user != nil {
				http.Redirect(w, r, safeNext(r.URL.Query().Get("next"), user.IsAdmin), http.StatusSeeOther)
				return
			}
		} else {
			if user == nil {
				next := url.QueryEscape(r.URL.RequestURI())
				http.Redirect(w, r, "/login?next="+next, http.StatusSeeOther)
				return
			}
			if route.admin && !user.IsAdmin {
				pageError(w, r, 403, "此页面仅管理员可访问。")
				return
			}
			if route.userID > 0 {
				if _, e := s.query.FindUser(r.Context(), route.userID); e != nil {
					if errors.Is(e, pgx.ErrNoRows) {
						pageError(w, r, 404, "用户不存在。")
					} else {
						pageError(w, r, 503, "暂时无法加载用户。")
					}
					return
				}
			}
		}
		if route.nodeID > 0 {
			var id int64
			if err := s.Pool.QueryRow(r.Context(), `SELECT id FROM nodes WHERE ($2::bigint=0 AND id=$1)
				OR (id=$2 AND coalesce(parent_node_id,id)=$1)`, route.nodeID, route.serverID).Scan(&id); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					message := "节点不存在。"
					if route.serverID > 0 {
						message = "服务器不存在。"
					}
					pageError(w, r, 404, message)
				} else {
					pageError(w, r, 503, "暂时无法加载节点。")
				}
				return
			}
		}
		// FileServer serves index.html at "/" and redirects literal "/index.html" requests.
		copy := r.Clone(r.Context())
		copy.URL.Path = "/"
		copy.URL.RawPath = ""
		w.Header().Set("Cache-Control", "no-store")
		static.ServeHTTP(w, copy)
	})
}

func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	u := ruleActor(r)
	s.users(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
}
func (s *Server) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if admin(w, r) {
			next(w, r)
		}
	}
}

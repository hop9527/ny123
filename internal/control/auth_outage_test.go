package control

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
)

func authRequest(s *Server, method, path, body string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://panel.example.test"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.Handler(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

// A database that cannot answer says nothing about the credentials. Login
// and management API keys must ask the client to retry, not reject them.
func TestLoginAndAPIKeyDuringOutageAre503(t *testing.T) {
	out := captureLog(t)
	s := New(fakePostgres(t, recoveryMode, nil))
	w := authRequest(s, "POST", "/api/v1/login", `{"username":"admin@example.test","password":"correct horse battery"}`, nil)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "暂时无法验证账号") {
		t.Fatalf("login during an outage answered %d %s", w.Code, w.Body.String())
	}
	w = authRequest(s, "GET", "/api/v1/admin/users", "", map[string]string{"Authorization": "Bearer " + strings.Repeat("k", 40)})
	if w.Code != 503 || !strings.Contains(w.Body.String(), "暂时无法验证 API 密钥") {
		t.Fatalf("API key during an outage answered %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(out.String(), "57P03") {
		t.Fatalf("outage cause not logged:\n%s", out.String())
	}
}

// Rejections the database did answer keep their 401.
func TestUnknownLoginAndAPIKeyStay401(t *testing.T) {
	text := func(v string) []byte { return []byte(v) }
	s := New(fakePostgres(t, nil, func(query string) []pgproto3.BackendMessage {
		if strings.Contains(query, "FROM site_settings") {
			return []pgproto3.BackendMessage{
				&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
					{Name: text("api_key_hash"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1},
					{Name: text("api_key_user_id"), DataTypeOID: 20, DataTypeSize: 8, TypeModifier: -1},
					{Name: text("exists"), DataTypeOID: 16, DataTypeSize: 1, TypeModifier: -1},
				}},
				&pgproto3.DataRow{Values: [][]byte{text("not-the-presented-key"), text("1"), text("f")}},
				&pgproto3.CommandComplete{CommandTag: text("SELECT 1")},
			}
		}
		// PostgreSQL refuses a name it cannot hold as text with a data error.
		if strings.Contains(query, "refused-name") {
			return []pgproto3.BackendMessage{&pgproto3.ErrorResponse{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "22021", Message: "invalid byte sequence for encoding UTF8"}}
		}
		// Any user lookup finds nobody.
		return []pgproto3.BackendMessage{
			&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: text("id"), DataTypeOID: 20, DataTypeSize: 8, TypeModifier: -1}}},
			&pgproto3.CommandComplete{CommandTag: text("SELECT 0")},
		}
	}))
	w := authRequest(s, "POST", "/api/v1/login", `{"username":"nobody@example.test","password":"correct horse battery"}`, nil)
	if w.Code != 401 || !strings.Contains(w.Body.String(), "账号或密码错误") {
		t.Fatalf("unknown account answered %d %s", w.Code, w.Body.String())
	}
	w = authRequest(s, "GET", "/api/v1/admin/users", "", map[string]string{"Authorization": "Bearer " + strings.Repeat("k", 40)})
	if w.Code != 401 {
		t.Fatalf("wrong API key answered %d %s", w.Code, w.Body.String())
	}
	// Names the database cannot hold are failed logins, not outages. The
	// first never reaches the database; the second gets a data error.
	for _, name := range []string{`admin\u0000`, `refused-name`} {
		w = authRequest(s, "POST", "/api/v1/login", `{"username":"`+name+`","password":"correct horse battery"}`, nil)
		if w.Code != 401 {
			t.Fatalf("login as %s answered %d %s", name, w.Code, w.Body.String())
		}
	}
}

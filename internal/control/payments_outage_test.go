package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/nekopass/nekopass/internal/payment"
	"github.com/nekopass/nekopass/internal/payment/epay"
)

func TestPaymentDBErrorLogsCause(t *testing.T) {
	out := captureLog(t)
	w := httptest.NewRecorder()
	paymentDBError(w, &pgconn.PgError{Code: "53100", Message: "could not extend file"})
	if w.Code != 503 || !strings.Contains(out.String(), "53100") {
		t.Fatalf("got %d, log:\n%s", w.Code, out.String())
	}
}

// A gateway notification that verified but could not be credited must leave
// enough in the log to credit it by hand, and nothing secret.
func TestVerifiedPaymentLostToDatabaseOutageIsLogged(t *testing.T) {
	out := captureLog(t)
	config := payment.Config{"url": "https://payment.example.test/", "pid": "1001", "key": "fixture-epay-key-not-real", "type": "alipay"}
	configJSON, _ := json.Marshal(config)
	text := func(v string) []byte { return []byte(v) }
	p := fakePostgres(t, nil, func(query string) []pgproto3.BackendMessage {
		if strings.Contains(query, "FROM shop_orders o JOIN payment_attempts a") {
			return []pgproto3.BackendMessage{
				&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{
					{Name: text("id"), DataTypeOID: 20, DataTypeSize: 8, TypeModifier: -1},
					{Name: text("user_id"), DataTypeOID: 20, DataTypeSize: 8, TypeModifier: -1},
					{Name: text("amount_cents"), DataTypeOID: 20, DataTypeSize: 8, TypeModifier: -1},
					{Name: text("config"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1},
					{Name: text("account_scope"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1},
				}},
				&pgproto3.DataRow{Values: [][]byte{text("7"), text("8"), text("1000"), configJSON, text("scope")}},
				&pgproto3.CommandComplete{CommandTag: text("SELECT 1")},
			}
		}
		// PostgreSQL ends every session when it restarts after a PANIC.
		return []pgproto3.BackendMessage{&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P02", Message: "terminating connection because of crash of another server process"}}
	})
	s := New(p)
	v := url.Values{"pid": {"1001"}, "type": {"alipay"}, "out_trade_no": {"R0123456789abcdef01234567"}, "trade_no": {"T2026120100042"}, "name": {"Nekopass 余额充值"}, "money": {"10.00"}, "trade_status": {"TRADE_SUCCESS"}, "sign_type": {"MD5"}}
	v.Set("sign", epay.Sign(config, v))
	w := httptest.NewRecorder()
	s.Handler(http.NotFoundHandler()).ServeHTTP(w, httptest.NewRequest("GET", "http://panel.example.test/api/v1/payments/notify/epay/5?"+v.Encode(), nil))
	if w.Code == 200 || strings.TrimSpace(w.Body.String()) != "fail" {
		t.Fatalf("an uncredited payment was acknowledged: %d %s", w.Code, w.Body.String())
	}
	log := out.String()
	for _, want := range []string{"level=ERROR", "verified payment not credited", "order=R0123456789abcdef01234567", "method_id=5", "user_id=8", "trade_no=T2026120100042", "amount=10.00", "57P02"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, config["key"]) {
		t.Fatalf("merchant key logged:\n%s", log)
	}
}

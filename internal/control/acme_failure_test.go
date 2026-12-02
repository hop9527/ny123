package control

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-acme/lego/v4/acme"
)

// legoObtainError wraps err the way Certificate.Obtain reports a failed domain.
func legoObtainError(err error) error {
	return fmt.Errorf("error: one or more domains had a problem:\n%w", errors.Join(fmt.Errorf("tls.example.test: %w", err)))
}

func TestCertificateFailureExplainsACMEProblems(t *testing.T) {
	out := captureLog(t)
	for _, tc := range []struct {
		problem *acme.ProblemDetails
		want    string
	}{
		{&acme.ProblemDetails{Type: "urn:ietf:params:acme:error:rateLimited", HTTPStatus: 429, Detail: "too many certificates (5) already issued for this exact set of identifiers"}, "频率限制"},
		{&acme.ProblemDetails{Type: "urn:ietf:params:acme:error:caa", HTTPStatus: 403, Detail: "CAA record for tls.example.test prevents issuance"}, "CAA"},
		{&acme.ProblemDetails{Type: "urn:ietf:params:acme:error:dns", HTTPStatus: 400, Detail: "DNS problem: NXDOMAIN looking up A for tls.example.test"}, "DNS"},
		{&acme.ProblemDetails{Type: "urn:ietf:params:acme:error:connection", HTTPStatus: 400, Detail: "Timeout during connect (likely firewall problem)"}, "80 端口"},
		{&acme.ProblemDetails{Type: "urn:ietf:params:acme:error:unauthorized", HTTPStatus: 403, Detail: "Invalid response from http://tls.example.test/.well-known/acme-challenge/x: 404"}, "域名验证未通过"},
		{&acme.ProblemDetails{Type: "urn:ietf:params:acme:error:serverInternal", HTTPStatus: 500, Detail: "internal error"}, certificateIssueFailed},
	} {
		out.Reset()
		got := certificateFailure(7, legoObtainError(fmt.Errorf("invalid challenge: %w", tc.problem)))
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: tls_error %q, want it to mention %q", tc.problem.Type, got, tc.want)
		}
		for _, want := range []string{"node_id=7", "acme_type=" + tc.problem.Type, fmt.Sprintf("acme_status=%d", tc.problem.HTTPStatus), tc.problem.Detail[:min(20, len(tc.problem.Detail))]} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: log lacks %q:\n%s", tc.problem.Type, want, out.String())
			}
		}
	}
	// lego returns rate limits as their own type around the problem document.
	limited := &acme.RateLimitedError{ProblemDetails: &acme.ProblemDetails{Type: "urn:ietf:params:acme:error:rateLimited", HTTPStatus: 429}}
	if got := certificateFailure(7, fmt.Errorf("acme: error: %w", limited)); !strings.Contains(got, "频率限制") {
		t.Fatalf("rate limit reported as %q", got)
	}
	out.Reset()
	certificateFailure(7, &acme.ProblemDetails{Type: "urn:ietf:params:acme:error:malformed", Detail: strings.Repeat("x", 5000)})
	if len(out.String()) > 1000 {
		t.Fatalf("problem detail not truncated: %d bytes logged", len(out.String()))
	}
}

func TestCertificateFailureLogsOwnErrorsButNotProviderErrors(t *testing.T) {
	out := captureLog(t)
	if got := certificateFailure(7, legoObtainError(fmt.Errorf("[tls.example.test] acme: error presenting token: %w", errHTTP01PortNotExposed))); got != certificateIssueFailed {
		t.Fatalf("tls_error %q", got)
	}
	if !strings.Contains(out.String(), errHTTP01PortNotExposed.Error()) {
		t.Fatalf("this package's own error not logged verbatim:\n%s", out.String())
	}
	out.Reset()
	secret := "fixture-alidns-access-key"
	certificateFailure(7, legoObtainError(fmt.Errorf("alidns: API call failed: AccessKeyId %s is invalid", secret)))
	if strings.Contains(out.String(), secret) || !strings.Contains(out.String(), "error_type=") {
		t.Fatalf("DNS provider error must be logged by type only:\n%s", out.String())
	}
}

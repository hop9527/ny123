package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/nekopass/nekopass/internal/networkpolicy"
	"golang.org/x/text/language"
)

var statusReservedIPs = func() *networkpolicy.Policy {
	policy, err := networkpolicy.Compile(networkpolicy.Defaults())
	if err != nil {
		panic(err)
	}
	return policy
}()

func publicCountryIP(ip netip.Addr) bool {
	return ip.Zone() == "" && ip.Unmap().IsGlobalUnicast() && !statusReservedIPs.Denied(ip)
}

var ipinfoCountryHTTP = &http.Client{
	Timeout: 4 * time.Second,
	// The provider has one fixed endpoint. A redirect to a website, a login
	// page or another host cannot supply an authoritative country response.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func lookupIPinfoCountry(ctx context.Context, ip netip.Addr) (string, time.Duration, error) {
	return requestIPinfoCountry(ctx, ipinfoCountryHTTP, ip)
}

func requestIPinfoCountry(ctx context.Context, client *http.Client, ip netip.Addr) (string, time.Duration, error) {
	if !publicCountryIP(ip) {
		return "", 0, errors.New("no public IP address for country lookup")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://ipinfo.io/"+ip.Unmap().String()+"/country", nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Accept", "text/plain")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var retry time.Duration
		if resp.StatusCode == http.StatusTooManyRequests {
			retry = ipinfoRetryAfter(resp.Header.Get("Retry-After"), time.Now())
		}
		return "", retry, fmt.Errorf("IPinfo returned HTTP %d", resp.StatusCode)
	}

	// A single two-letter code and an optional newline are all this field returns.
	const maxBody = 16
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return "", 0, err
	}
	code := strings.TrimSpace(string(body))
	if len(body) <= maxBody && len(code) == 2 {
		region, err := language.ParseRegion(code)
		if err == nil && region.IsCountry() && region.String() == code {
			return code, 0, nil
		}
	}
	return "", 0, errors.New("IPinfo returned no recognized country code")
}

func ipinfoRetryAfter(header string, now time.Time) time.Duration {
	const maxDelay = 24 * time.Hour
	const minDelay = time.Minute
	value := strings.TrimSpace(header)
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		if seconds >= uint64(maxDelay/time.Second) {
			return maxDelay
		}
		return max(minDelay, time.Duration(seconds)*time.Second)
	} else if errors.Is(err, strconv.ErrRange) {
		return maxDelay
	}
	if date, err := http.ParseTime(value); err == nil {
		return min(maxDelay, max(minDelay, date.Sub(now)))
	}
	return time.Hour
}

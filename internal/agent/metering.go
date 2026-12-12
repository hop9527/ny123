package agent

import (
	"context"
	"errors"
	"math"
	"net"
	"time"

	"github.com/nekopass/nekopass/internal/billing"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"golang.org/x/time/rate"
)

type meteringKey struct{}
type billedConn struct {
	net.Conn
	rate int64
}

func (c *billedConn) CloseWrite() error {
	if v, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return v.CloseWrite()
	}
	return nil
}
func ruleRate(r *pb.Rule) int64 {
	if !r.GetMeteringConfigured() {
		return billing.Scale
	}
	return r.TrafficRate
}
func connectionRate(c net.Conn, r *pb.Rule) int64 {
	if v, ok := c.(*billedConn); ok {
		return v.rate
	}
	return ruleRate(r)
}

// Each write supplies storage for one reservation. Pass its pointer through
// settlement so multiple completion paths observe the same settled flag.
type trafficReservation struct {
	a         *Account
	n         int
	rate      int64
	unlimited bool
	settled   bool // protected by a.mu
}

// Charge allowance is reserved before writing. Fractional credit belongs to
// the account, not a connection, so opening many tiny streams cannot round
// each stream down or reuse one fraction concurrently.
func (a *Account) reserveTraffic(n int, rate int64, out *trafficReservation, exact ...bool) (*trafficReservation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validLocked() {
		return nil, ErrQuota
	}
	return a.reserveTrafficLocked(n, rate, out, len(exact) > 0 && exact[0], time.Time{})
}

// reserveTrafficLocked is reserveTraffic for a caller that holds a.mu and has
// checked validity. A zero now is read from the clock only when needed.
func (a *Account) reserveTrafficLocked(n int, rate int64, out *trafficReservation, exact bool, now time.Time) (*trafficReservation, error) {
	if n < 0 || n > maxDatagram || rate < 0 || rate > 2*billing.MaxRate {
		return nil, ErrQuota
	}
	unlimited := a.policy.QuotaUnlimited
	if rate == 0 {
		*out = trafficReservation{a: a, n: n, rate: rate, unlimited: unlimited}
		return out, nil
	}
	if a.policy.MeteringConfigured && a.policy.QuotaBlocked {
		return nil, ErrQuota
	}
	if now.IsZero() {
		now = time.Now()
	}
	a.wanted = now
	cost := int64(n) * rate
	credit := &a.credit
	if unlimited {
		credit = &a.unlimitedCredit
	}
	needed := max(int64(0), (cost-a.weightCredit+billing.Scale-1)/billing.Scale)
	if exact && !unlimited && *credit+a.disk.Issued-a.disk.Spent-a.disk.Released < needed {
		return nil, nil
	}
	if *credit < needed {
		block := max(int64(ReservationBlock), needed-*credit)
		if unlimited {
			block = min(block, math.MaxInt64-a.disk.Spent-a.disk.UnlimitedSpent)
			if block > 0 {
				a.disk.UnlimitedSpent += block
			}
		} else {
			block = min(block, a.disk.Issued-a.disk.Spent-a.disk.Released)
			if block > 0 {
				a.disk.Spent += block
			}
		}
		if block > 0 {
			if err := a.persist(); err != nil {
				return nil, err
			}
			*credit += block
		}
	}
	if *credit < needed { // Only multiply bounded values after the full request did not fit.
		n = int(min(int64(n), (*credit*billing.Scale+a.weightCredit)/rate))
		if n == 0 {
			return nil, nil
		}
		cost = int64(n) * rate
		needed = max(int64(0), (cost-a.weightCredit+billing.Scale-1)/billing.Scale)
	}
	*credit -= needed
	a.weightCredit += needed*billing.Scale - cost
	*out = trafficReservation{a: a, n: n, rate: rate, unlimited: unlimited}
	return out, nil
}
func (a *Account) takeTraffic(ctx context.Context, n int, rate int64, out *trafficReservation) (*trafficReservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	reservation, err := a.reserveTraffic(n, rate, out)
	if reservation != nil || err != nil {
		return reservation, err
	}
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, ErrQuota
		case <-ticker.C:
			reservation, err = a.reserveTraffic(n, rate, out)
			if reservation != nil || err != nil {
				return reservation, err
			}
		}
	}
}
func (r *trafficReservation) finish(written int) {
	if r == nil || r.a == nil {
		return
	}
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	r.finishLocked(written)
}

// finishLocked settles a reservation while its account's mutex is held.
func (r *trafficReservation) finishLocked(written int) {
	a := r.a
	if r.settled {
		return
	}
	r.settled = true
	written = max(0, min(written, r.n))
	refund := int64(r.n-written) * r.rate
	if r.unlimited == a.unlimitedMode {
		credit := &a.credit
		if r.unlimited {
			credit = &a.unlimitedCredit
		}
		refund += a.weightCredit
		*credit += refund / billing.Scale
		a.weightCredit = refund % billing.Scale
	}
	cost := int64(written) * r.rate
	charge := max(int64(0), (cost-a.disk.ChargeFraction+billing.Scale-1)/billing.Scale)
	if a.disk.Traffic > math.MaxInt64-int64(written) || a.disk.Charged > math.MaxInt64-charge {
		a.failLocked(errors.New("traffic counter exhausted"))
		return
	}
	a.disk.Traffic += int64(written)
	a.disk.Charged += charge
	a.disk.ChargeFraction += charge*billing.Scale - cost
}
func (a *Account) beginMeter(rate int64) func() {
	if rate == 0 {
		return func() {}
	}
	a.paidActive.Add(1)
	a.mu.Lock()
	a.wanted = time.Now()
	a.mu.Unlock()
	return func() { a.paidActive.Add(-1) }
}

// reserveUDPBatch admits datagrams in order under one lock and one clock
// reading. Each must pass the rule limiter when present, then the account
// limiter, and then reserve its exact charge. ok[i] reports whether datagram i
// may be sent; its reservation is out[i]. Datagrams refused by a limiter are
// dropped. While the account is invalid every datagram is dropped, and the
// association's periodic check ends it. Any other refusal ends the batch and
// returns the error that ends the association.
func (a *Account) reserveUDPBatch(sizes []int, trafficRate int64, rule *rate.Limiter, out []trafficReservation, ok []bool) error {
	clear(ok)
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if !a.validAtLocked(now) {
		return nil
	}
	// configure holds a.mu too. Skip both limiter locks for the whole
	// batch when there is no account speed cap, regardless of quota.
	limitSpeed := !a.noSpeedLimit.Load()
	for i, n := range sizes {
		if rule != nil {
			if rule.Burst() < n {
				rule.SetBurst(n)
			}
			if !rule.AllowN(now, n) {
				continue
			}
		}
		if limitSpeed {
			if a.limiter.Burst() < n {
				a.limiter.SetBurst(n)
			}
			if !a.limiter.AllowN(now, n) {
				continue
			}
		}
		r, err := a.reserveTrafficLocked(n, trafficRate, &out[i], true, now)
		if err != nil {
			return err
		}
		if r == nil {
			return ErrQuota
		}
		if r.n != n {
			r.finishLocked(0)
			return ErrQuota
		}
		ok[i] = true
	}
	return nil
}

// finishUDPBatch settles reservations from reserveUDPBatch; written[i] is the
// number of payload bytes of datagram i that were sent.
func (a *Account) finishUDPBatch(out []trafficReservation, ok []bool, written []int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range out {
		if ok[i] {
			out[i].finishLocked(written[i])
		}
	}
}

// billingAllowed answers the relay's periodic re-check without taking mu in the
// common case. A busy exit asked this for every stream, and the mutex queued
// those questions behind the quota accounting of the streams that were actually
// moving bytes. The locked path stays for every case the snapshot cannot decide.
func (a *Account) billingAllowed(rate int64) bool {
	if a.authReady.Load() {
		expires := a.authExpires.Load()
		if expires == 0 || wallSeconds() < expires {
			if rate == 0 || !a.authQuotaBlocked.Load() {
				return true
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.validLocked() && (rate == 0 || !a.policy.MeteringConfigured || !a.policy.QuotaBlocked)
}

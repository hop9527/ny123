package agent

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"golang.org/x/time/rate"
)

const BufferSize = 32 << 10
const ReservationBlock int64 = 16 << 20

var ErrQuota = errors.New("quota exhausted or no offline allowance")

type Account struct {
	weightCredit    int64
	paidActive      atomic.Int64
	mu              sync.Mutex
	id              int64
	disk            DiskUser
	credit          int64
	unlimitedCredit int64
	unlimitedMode   bool
	state           *State
	policy          *pb.UserPolicy
	limiter         *rate.Limiter
	// noSpeedLimit lets the relay skip the limiter for an account without a
	// speed cap: WaitN still takes its lock and reads the clock for every
	// 32 KiB it is asked about.
	noSpeedLimit     atomic.Bool
	authReady        atomic.Bool
	authExpires      atomic.Int64
	authQuotaBlocked atomic.Bool
	active           atomic.Int64
	wanted           time.Time
	fatal            error
	ips              map[string]int
	// hold keeps idle allowance from being released while the panel's quota
	// period for this user is behind the local one: the panel has no grant
	// to record the release against and would refuse the node's reports.
	hold bool
}

func newAccount(id int64, d DiskUser, s *State) *Account {
	if !d.Metered {
		d.Charged = d.Traffic
		d.Metered = true
	}
	return &Account{id: id, disk: d, state: s, limiter: rate.NewLimiter(1, BufferSize)}
}
func (a *Account) configure(p *pb.UserPolicy) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.QuotaEpoch != a.disk.Epoch {
		return errors.New("quota epoch requires a new account instance")
	}
	a.hold = false
	if a.unlimitedMode != p.QuotaUnlimited {
		a.credit = 0
		a.unlimitedCredit = 0
		a.weightCredit = 0
	}
	a.unlimitedMode = p.QuotaUnlimited
	a.policy = p
	limit := rate.Limit(p.SpeedBps)
	if p.SpeedBps == 0 {
		limit = rate.Inf
	}
	a.limiter.SetLimit(limit)
	a.noSpeedLimit.Store(p.SpeedBps == 0)
	// About 10 ms of burst capacity, bounded to avoid large short transfers bypassing the cap.
	a.limiter.SetBurst(int(max(int64(BufferSize), min(p.SpeedBps/100, 1<<20))))
	// The next checkpoint stores a raised allowance. Losing it in a crash is
	// harmless: the panel sends it again, and spending persists it first.
	if p.Issued > a.disk.Issued {
		a.disk.Issued = p.Issued
	}
	a.publishLocked()
	return nil
}
func (a *Account) persist() error {
	e := a.state.SaveUser(a.id, a.disk)
	if e != nil {
		a.failLocked(e)
	}
	return e
}

// failLocked also revokes the cached authorization used by active relays.
func (a *Account) failLocked(err error) {
	a.fatal = err
	a.publishLocked()
}

// publishLocked republishes the lock-free authorization answers; caller holds mu.
func (a *Account) publishLocked() {
	ready := a.fatal == nil && a.policy != nil && a.policy.Enabled
	var expires int64
	var blocked bool
	if ready {
		expires = a.policy.ExpiresUnix
		blocked = a.policy.MeteringConfigured && a.policy.QuotaBlocked
	}
	a.authExpires.Store(expires)
	a.authQuotaBlocked.Store(blocked)
	a.authReady.Store(ready)
}

// expiresAt reports the expiry the lock-free snapshot knows, or 0 for never.
func (a *Account) expiresAt() int64 { return a.authExpires.Load() }

// serving answers "may this account be forwarded for right now?" without
// taking the account lock. The UDP ingress asks it for every datagram it
// receives, and that lock was contended with the quota accounting of the
// associations actually moving bytes. Callers treat a false result as a
// refusal for that packet; the periodic association check still ends the
// session, so a stale snapshot cannot keep traffic flowing indefinitely.
func (a *Account) serving() bool {
	if !a.authReady.Load() {
		// No snapshot yet (an account configured by a path that bypassed
		// configure, or a freshly created one): fall back to the authoritative
		// check. This is the cold case, so taking the lock is fine and keeps a
		// listener from dropping traffic that is in fact still authorized.
		return a.valid()
	}
	expires := a.authExpires.Load()
	return expires == 0 || wallSeconds() < expires
}
func (a *Account) validLocked() bool {
	return a.fatal == nil && a.policy != nil && a.policy.Enabled && (a.policy.ExpiresUnix == 0 || time.Now().Unix() < a.policy.ExpiresUnix)
}

// validAtLocked is validLocked for a caller that has already read the clock.
func (a *Account) validAtLocked(now time.Time) bool {
	return a.fatal == nil && a.policy != nil && a.policy.Enabled && (a.policy.ExpiresUnix == 0 || now.Unix() < a.policy.ExpiresUnix)
}
func (a *Account) valid() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.validLocked() }
func (a *Account) acquire() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validLocked() || (a.policy.MaxConnections > 0 && a.active.Load() >= a.policy.MaxConnections) {
		return false
	}
	a.active.Add(1)
	if !a.policy.MeteringConfigured {
		a.wanted = time.Now()
	}
	return true
}

// Local accounting is durable in blocks in both modes. Unlimited traffic
// never requests or consumes a finite grant, including while disconnected.
func (a *Account) tryTake(n int) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validLocked() {
		return 0, errors.New("user disabled, expired or persistence failed")
	}
	a.wanted = time.Now()
	if a.policy.QuotaUnlimited {
		if a.unlimitedCredit == 0 {
			block := min(ReservationBlock, math.MaxInt64-a.disk.Spent-a.disk.UnlimitedSpent)
			if block <= 0 {
				return 0, errors.New("traffic accounting counter exhausted")
			}
			a.disk.UnlimitedSpent += block
			if err := a.persist(); err != nil {
				return 0, err
			}
			a.unlimitedCredit = block
		}
		size := min(int64(n), a.unlimitedCredit)
		a.unlimitedCredit -= size
		return int(size), nil
	}
	if a.credit == 0 {
		available := a.disk.Issued - a.disk.Spent - a.disk.Released
		if available > 0 {
			block := min(ReservationBlock, available)
			if block > math.MaxInt64-a.disk.Spent-a.disk.UnlimitedSpent {
				return 0, errors.New("traffic accounting counter exhausted")
			}
			a.disk.Spent += block
			if err := a.persist(); err != nil {
				return 0, err
			}
			a.credit = block
		}
	}
	size := min(int64(n), a.credit)
	a.credit -= size
	return int(size), nil
}
func (a *Account) take(ctx context.Context, n int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if size, err := a.tryTake(n); size > 0 || err != nil {
		return size, err
	}
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-deadline.C:
			return 0, ErrQuota
		case <-ticker.C:
			if size, err := a.tryTake(n); size > 0 || err != nil {
				return size, err
			}
		}
	}
}
func (a *Account) count(n int) {
	a.mu.Lock()
	a.disk.Traffic += int64(n)
	a.disk.Charged += int64(n)
	a.mu.Unlock()
}

// waitTraffic applies the account's speed limit to n bytes. An account with no
// speed cap returns at once: rate.Limiter.WaitN would still take its mutex and
// read the clock for every 32 KiB the relay hands it.
func (a *Account) waitTraffic(ctx context.Context, n int) error {
	if a.noSpeedLimit.Load() {
		return nil
	}
	return a.limiter.WaitN(ctx, n)
}

// Caller holds mu through the atomic checkpoint so a reservation cannot be overwritten.
// An idle finite account returns its allowance only when release is set: while
// the panel is unreachable it could not be issued again when the user returns.
func (a *Account) report(release bool) (*pb.Usage, bool, error) {
	// Release only durable, unused allowance. Reserved blocks never re-enter the global pool.
	active := a.active.Load()
	if a.policy != nil && a.policy.MeteringConfigured {
		active = a.paidActive.Load()
	}
	wanted := a.validLocked() && (active > 0 || time.Since(a.wanted) < 10*time.Second)
	unlimited := a.policy != nil && a.policy.QuotaUnlimited
	if unlimited || (release && !a.hold && !wanted && time.Since(a.wanted) > 30*time.Second) {
		available := a.disk.Issued - a.disk.Spent - a.disk.Released
		if available > 0 {
			a.disk.Released += available
		}
	}
	return &pb.Usage{UserId: a.id, Spent: a.disk.Spent, Released: a.disk.Released, Traffic: a.disk.Traffic, UnlimitedSpent: a.disk.UnlimitedSpent, QuotaUnlimited: unlimited, QuotaEpoch: a.disk.Epoch, ChargedBytes: a.disk.Charged}, wanted && !unlimited, nil
}

func (a *Account) addIP(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.validLocked() {
		return false
	}
	if a.ips == nil {
		a.ips = map[string]int{}
	}
	if a.ips[ip] == 0 && a.policy.IpLimit > 0 && len(a.ips) >= int(a.policy.IpLimit) {
		return false
	}
	a.ips[ip]++
	return true
}
func (a *Account) removeIP(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ips[ip]--
	if a.ips[ip] <= 0 {
		delete(a.ips, ip)
	}
}

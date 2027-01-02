package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis is an optional accelerator for the counters that must survive
// restarts and stay correct across instances: the RPM windows, the login
// failure throttle and the per-user storage cache. Every operation is capped
// by redisTimeout and fails open — on any error the caller falls back to the
// in-process implementation for redisCooldown, so a degraded Redis can slow
// nothing down and block nobody.
const (
	redisTimeout    = 500 * time.Millisecond
	redisCooldown   = 30 * time.Second
	storageCacheTTL = time.Minute

	loginFailLimit   = 5
	loginFailLockout = 5 * time.Minute
)

// redisKeyPrefix namespaces every key this service writes — the Redis
// instance is shared with other applications on the host. Every key literal
// in this package must be built on it.
const redisKeyPrefix = "better-context-engine:"

// failEntry is the in-process fallback for one login-failure counter.
type failEntry struct {
	count   int
	expires time.Time
}

func newRedisClient(addr, password string, db int) *redis.Client {
	if addr == "" {
		return nil
	}
	return redis.NewClient(&redis.Options{DB: db, Addr: addr, Password: password, DialTimeout: redisTimeout, ReadTimeout: redisTimeout, WriteTimeout: redisTimeout})
}

func (s *Server) redisUsable() bool {
	if s.redis == nil {
		return false
	}
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	return time.Now().After(s.redisDownUntil)
}

func (s *Server) noteRedisError(ctx context.Context, op string, err error) {
	// A caller canceling or timing out their own HTTP request aborts the
	// derived redisCtx too; that is client churn, never a Redis outage.
	if ctx != nil && ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return
	}
	s.quotaMu.Lock()
	s.redisDownUntil = time.Now().Add(redisCooldown)
	s.quotaMu.Unlock()
	s.logger.Warn("redis unavailable, using in-process counters", "op", op, "error", err)
}

func redisCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, redisTimeout)
}

// allowRPMRedis consumes one slot of the caller's fixed 60-second window in
// Redis. The second return reports whether Redis handled the check at all.
func (s *Server) allowRPMRedis(ctx context.Context, userID, kind string, limit int) (bool, bool) {
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	key := fmt.Sprintf(redisKeyPrefix+"rpm:%s:%s:%d", userID, kind, time.Now().Unix()/60)
	pipe := s.redis.Pipeline()
	count := pipe.Incr(rctx, key)
	pipe.Expire(rctx, key, 2*time.Minute)
	if _, err := pipe.Exec(rctx); err != nil {
		s.noteRedisError(ctx, "rpm", err)
		return false, false
	}
	return count.Val() <= int64(limit), true
}

// cloudflareRanges are Cloudflare's published edge ranges
// (https://www.cloudflare.com/ips/), enabled by the "cloudflare" keyword in
// BCE_TRUSTED_PROXIES. With Cloudflare in front of the host proxy the
// forwarded chain reads "client, cf-edge"; trusting the edge hop lets the
// right-to-left scan stop at the real client instead of the edge IP.
var cloudflareRanges = []string{
	"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22",
	"141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
	"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
	"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
	"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32",
	"2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
}

func parseTrustedProxies(raw string) []netip.Prefix {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "none") {
		return nil
	}
	var parts []string
	for _, part := range strings.Split(raw, ",") {
		if strings.EqualFold(strings.TrimSpace(part), "cloudflare") {
			parts = append(parts, cloudflareRanges...)
			continue
		}
		parts = append(parts, part)
	}
	var out []netip.Prefix
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if p, err := netip.ParsePrefix(part); err == nil {
			out = append(out, p.Masked())
			continue
		}
		if ip, err := netip.ParseAddr(part); err == nil {
			ip = ip.Unmap()
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
		}
	}
	return out
}

func (s *Server) isTrustedProxy(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range s.trustedProxies {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP resolves the caller's IP while resisting X-Forwarded-For spoofing:
// forwarded headers are honored only when RemoteAddr is a trusted reverse
// proxy, and X-Forwarded-For is scanned right-to-left past trusted proxy hops
// so a client-prepended fake IP on the left cannot override the real peer IP.
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remoteIP, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return strings.TrimSpace(host)
	}
	remoteIP = remoteIP.Unmap()
	if !s.isTrustedProxy(remoteIP) {
		return remoteIP.String()
	}
	fwd := r.Header.Get("X-Forwarded-For")
	if fwd == "" {
		return remoteIP.String()
	}
	parts := strings.Split(fwd, ",")
	var leftmostValid netip.Addr
	for i := len(parts) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		leftmostValid = ip
		if !s.isTrustedProxy(ip) {
			return ip.String()
		}
	}
	if leftmostValid.IsValid() {
		return leftmostValid.String()
	}
	return remoteIP.String()
}

func loginFailKeys(username, ip string) [2]string {
	return [2]string{redisKeyPrefix + "loginfail:u:" + strings.ToLower(username), redisKeyPrefix + "loginfail:ip:" + ip}
}

// beginLoginScript counts an attempt against the username, KEYS[1], unless it
// or the IP, KEYS[2], is at the limit already.
var beginLoginScript = redis.NewScript(`
for _, key in ipairs(KEYS) do
	if tonumber(redis.call('GET', key) or '0') >= tonumber(ARGV[1]) then return 0 end
end
redis.call('INCR', KEYS[1])
if redis.call('PTTL', KEYS[1]) < 0 then redis.call('PEXPIRE', KEYS[1], ARGV[2]) end
return 1`)

// beginLogin reports whether a password may be tried: not once the username or
// the source IP has used up its loginFailLimit. Argon2 alone only slows online
// brute force; this locks it out for loginFailLockout per dimension.
//
// An attempt counts against the username before the password is checked:
// counted after, any number sent at the same moment would get through. Against
// the IP only failures count, as a whole office may sign in from one address;
// loginPassed looks at it again instead. Each attempt ends with loginFailed,
// loginPassed or uncountLogin.
func (s *Server) beginLogin(ctx context.Context, username, ip string) bool {
	keys := loginFailKeys(username, ip)
	if s.redisUsable() {
		rctx, cancel := redisCtx(ctx)
		defer cancel()
		allowed, err := beginLoginScript.Run(rctx, s.redis, keys[:], loginFailLimit, loginFailLockout.Milliseconds()).Int()
		if err == nil {
			return allowed == 1
		}
		s.noteRedisError(ctx, "login-throttle", err)
	}
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	if s.loginFailsLocked(keys[0]).count >= loginFailLimit || s.loginFailsLocked(keys[1]).count >= loginFailLimit {
		return false
	}
	entry := s.loginFailsLocked(keys[0])
	if entry.count++; entry.count == 1 {
		entry.expires = time.Now().Add(loginFailLockout)
	}
	s.loginFails[keys[0]] = entry
	return true
}

// loginFailsLocked is the counter of a key, empty once it has expired.
func (s *Server) loginFailsLocked(key string) failEntry {
	entry := s.loginFails[key]
	if time.Now().After(entry.expires) {
		delete(s.loginFails, key)
		return failEntry{}
	}
	return entry
}

// loginFailed counts the failure against the IP as well and re-arms both
// lockout windows, so an ongoing attack stays locked until it pauses.
func (s *Server) loginFailed(ctx context.Context, username, ip string) {
	keys := loginFailKeys(username, ip)
	if s.redisUsable() {
		rctx, cancel := redisCtx(ctx)
		defer cancel()
		pipe := s.redis.Pipeline()
		pipe.Incr(rctx, keys[1])
		for _, key := range keys {
			pipe.Expire(rctx, key, loginFailLockout)
		}
		_, err := pipe.Exec(rctx)
		if err == nil {
			return
		}
		s.noteRedisError(ctx, "login-throttle", err)
	}
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	name, source := s.loginFailsLocked(keys[0]), s.loginFailsLocked(keys[1])
	source.count++
	name.expires = time.Now().Add(loginFailLockout)
	source.expires = name.expires
	s.loginFails[keys[0]], s.loginFails[keys[1]] = name, source
}

// loginPassed forgives the username its failures after the right password. It
// reports false when the IP was locked out in the meantime: the password then
// does not count, or guesses sent all at once would get around the lockout.
// The IP counter is left to expire on its own so a compromised account cannot
// be used to reset an IP-wide lockout.
func (s *Server) loginPassed(ctx context.Context, username, ip string) bool {
	keys := loginFailKeys(username, ip)
	if s.redisUsable() {
		rctx, cancel := redisCtx(ctx)
		defer cancel()
		n, err := s.redis.Get(rctx, keys[1]).Int()
		if err == nil && n >= loginFailLimit {
			return false
		}
		if err == nil || errors.Is(err, redis.Nil) {
			err = s.redis.Del(rctx, keys[0]).Err()
		}
		if err != nil {
			s.noteRedisError(ctx, "login-throttle", err)
		}
	}
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	if s.loginFailsLocked(keys[1]).count >= loginFailLimit {
		return false
	}
	delete(s.loginFails, keys[0])
	return true
}

// uncountLoginScript takes one attempt back from a counter that still exists.
var uncountLoginScript = redis.NewScript(`if redis.call('EXISTS', KEYS[1]) == 1 and redis.call('DECR', KEYS[1]) <= 0 then redis.call('DEL', KEYS[1]) end return 1`)

// uncountLogin takes back an attempt whose password was never checked.
func (s *Server) uncountLogin(ctx context.Context, username string) {
	key := loginFailKeys(username, "")[0]
	if s.redisUsable() {
		rctx, cancel := redisCtx(ctx)
		defer cancel()
		err := uncountLoginScript.Run(rctx, s.redis, []string{key}).Err()
		if err == nil {
			return
		}
		s.noteRedisError(ctx, "login-throttle", err)
	}
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	if entry := s.loginFailsLocked(key); entry.count > 0 {
		entry.count--
		s.loginFails[key] = entry
	}
}

// storageBytesRedis serves the per-user storage total from Redis, computing
// it from the database on a miss. The second return reports whether Redis
// handled the lookup.
func (s *Server) storageBytesRedis(ctx context.Context, userID string) (int64, bool) {
	key := redisKeyPrefix + "storage:" + userID
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	total, err := s.redis.Get(rctx, key).Int64()
	if err == nil {
		return total, true
	}
	if !errors.Is(err, redis.Nil) {
		s.noteRedisError(ctx, "storage-cache", err)
		return 0, false
	}
	total = s.computeStorageBytes(ctx, userID)
	if err := s.redis.Set(rctx, key, total, storageCacheTTL).Err(); err != nil {
		s.noteRedisError(ctx, "storage-cache", err)
	}
	return total, true
}

// storageBumpScript adds to the cached total only while the entry exists,
// and refreshes the TTL on every bump: during a continuous upload session the
// accumulated estimate must stay alive (before the first retrieval archives
// the snapshot, the database truth is 0, so an expiry mid-session would reset
// the ceiling check). Once uploads pause for a TTL the database truth wins.
var storageBumpScript = redis.NewScript(`if redis.call('EXISTS', KEYS[1]) == 1 then local v = redis.call('INCRBY', KEYS[1], ARGV[1]) redis.call('PEXPIRE', KEYS[1], ARGV[2]) return v end return 0`)

func (s *Server) noteStoredBytesRedis(ctx context.Context, userID string, n int64) bool {
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	if err := storageBumpScript.Run(rctx, s.redis, []string{redisKeyPrefix + "storage:" + userID}, n, storageCacheTTL.Milliseconds()).Err(); err != nil {
		s.noteRedisError(ctx, "storage-cache", err)
		return false
	}
	return true
}

// quotaBlockTTL bounds how long an over-limit user is refused from the cheap
// block flag before the full quota math runs again — it self-heals after an
// admin raises the limits or the daily counter resets at Beijing midnight.
const quotaBlockTTL = 10 * time.Minute

func quotaBlockKey(userID string) string { return redisKeyPrefix + "quota:block:" + userID }

// quotaBlocked reports whether the user was recently refused for exceeding
// the upload/storage ceiling. Checked before the upload body is even read:
// observed clients retry a rejected upload every few seconds for hours, and
// parsing megabytes of JSON just to refuse again is pure wasted CPU. This is
// a Redis-only accelerator — without Redis the full check simply runs.
func (s *Server) quotaBlocked(ctx context.Context, userID string) bool {
	if !s.redisUsable() {
		return false
	}
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	n, err := s.redis.Exists(rctx, quotaBlockKey(userID)).Result()
	if err != nil {
		s.noteRedisError(ctx, "quota-block", err)
		return false
	}
	return n > 0
}

// setQuotaBlock arms the fast-refusal flag after a storage-ceiling refusal.
func (s *Server) setQuotaBlock(ctx context.Context, userID string) {
	if !s.redisUsable() {
		return
	}
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	if err := s.redis.Set(rctx, quotaBlockKey(userID), "1", quotaBlockTTL).Err(); err != nil {
		s.noteRedisError(ctx, "quota-block", err)
	}
}

// clearQuotaBlock lifts the fast-refusal flag immediately — called when the
// user frees space by deleting a project, so they are not stuck waiting out
// the TTL after fixing the very thing they were refused for.
func (s *Server) clearQuotaBlock(ctx context.Context, userID string) {
	if !s.redisUsable() {
		return
	}
	rctx, cancel := redisCtx(ctx)
	defer cancel()
	if err := s.redis.Del(rctx, quotaBlockKey(userID)).Err(); err != nil {
		s.noteRedisError(ctx, "quota-block", err)
	}
}

// dropStorageCache invalidates the user's cached storage total everywhere —
// called after a project deletion so the freed space is visible immediately.
func (s *Server) dropStorageCache(ctx context.Context, userID string) {
	s.quotaMu.Lock()
	delete(s.storageCache, userID)
	s.quotaMu.Unlock()
	if s.redisUsable() {
		rctx, cancel := redisCtx(ctx)
		defer cancel()
		if err := s.redis.Del(rctx, redisKeyPrefix+"storage:"+userID).Err(); err != nil {
			s.noteRedisError(ctx, "storage-cache", err)
		}
	}
}

package httpapi

import (
	"context"
	"time"
)

// recentUploadsTTL is how long an upload can wait to be published. Publishing
// answers 409 afterwards and the client sends the files again.
const recentUploadsTTL = 2 * time.Hour

type recentUploads struct {
	names map[string]bool
	until time.Time
}

func recentUploadsKey(userID string) string { return redisKeyPrefix + "uploaded:" + userID }

// noteUploads remembers which files the caller has sent: nothing refers to them
// until they are published, and a publish may only name files the caller has.
func (s *Server) noteUploads(ctx context.Context, userID string, names []string) {
	if len(names) == 0 {
		return
	}
	if s.redisUsable() {
		members := make([]any, len(names))
		for i, name := range names {
			members[i] = name
		}
		rctx, cancel := redisCtx(ctx)
		defer cancel()
		pipe := s.redis.Pipeline()
		pipe.SAdd(rctx, recentUploadsKey(userID), members...)
		pipe.Expire(rctx, recentUploadsKey(userID), recentUploadsTTL)
		_, err := pipe.Exec(rctx)
		if err == nil {
			return
		}
		s.noteRedisError(ctx, "uploads", err)
	}
	now := time.Now()
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	for id, u := range s.recentUploads {
		if now.After(u.until) {
			delete(s.recentUploads, id)
		}
	}
	u := s.recentUploads[userID]
	if u.names == nil {
		u.names = map[string]bool{}
	}
	for _, name := range names {
		u.names[name] = true
	}
	u.until = now.Add(recentUploadsTTL)
	s.recentUploads[userID] = u
}

// addRecentUploads marks in held the names the caller has sent lately.
func (s *Server) addRecentUploads(ctx context.Context, userID string, names []string, held map[string]bool) {
	s.quotaMu.Lock()
	if u := s.recentUploads[userID]; time.Now().Before(u.until) {
		for _, name := range names {
			if u.names[name] {
				held[name] = true
			}
		}
	}
	s.quotaMu.Unlock()
	var ask []any
	for _, name := range names {
		if !held[name] {
			ask = append(ask, name)
		}
	}
	const batch = 5000
	for len(ask) > 0 && s.redisUsable() {
		part := ask[:min(batch, len(ask))]
		ask = ask[len(part):]
		rctx, cancel := redisCtx(ctx)
		found, err := s.redis.SMIsMember(rctx, recentUploadsKey(userID), part...).Result()
		cancel()
		if err != nil {
			s.noteRedisError(ctx, "uploads", err)
			return
		}
		for i, ok := range found {
			if ok {
				held[part[i].(string)] = true
			}
		}
	}
}

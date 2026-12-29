package server

import (
	"context"
	"log/slog"
	"time"
)

const loginCloseDelay = 200 * time.Millisecond

// watchLogins closes the connections of logins that ended: past their expiry,
// or by a change of the store (wake). Their authority is gone already
// (TaskStore.CredentialAccepts reads the store on every request); closing tells
// the peer. A login that ends takes the user's data-plane grants with it, since
// the runner would honour one until its TTL with no connection behind it; a
// user with another login still open asks again.
func (s *Server) watchLogins(ctx context.Context, wake <-chan struct{}) {
	for {
		now := time.Now()
		for _, user := range s.cfg.OIDC.TakeEnded(now) {
			closed := s.dropStaleCredentialConns(user)
			s.revokeDataPlaneForTask(user)
			slog.Info("login ended", "user", s.tasks.UserName(taskIDFromHex(user)), "conns_closed", closed)
		}
		var fire <-chan time.Time
		var timer *time.Timer
		if next := s.cfg.OIDC.NextExpiry(now); !next.IsZero() {
			timer = time.NewTimer(max(time.Until(next), 0))
			fire = timer.C
		}
		select {
		case <-ctx.Done():
		case <-wake:
			// The request that ended a login may have come over it: its answer
			// goes out before the connection closes. Its authority is gone.
			select {
			case <-ctx.Done():
			case <-time.After(loginCloseDelay):
			}
		case <-fire:
		}
		if timer != nil {
			timer.Stop()
		}
		if ctx.Err() != nil {
			return
		}
	}
}

// endLogins ends a disabled user's logins and keeps the links, so the user can
// log in again once enabled.
func (s *Server) endLogins(user string) {
	if err := s.cfg.OIDC.EndLogins(user); err != nil {
		slog.Error("user disabled, but their logins stay recorded; they work again if the user is enabled", "user", user, "err", err)
	}
}

// forgetPrunedUsers drops the links of the users in ids whose row is gone: an
// identity still linked to one could not be linked to anybody else.
func (s *Server) forgetPrunedUsers(ids []string) {
	for _, id := range ids {
		if s.tasks.IsUser(id) {
			continue
		}
		if err := s.cfg.OIDC.ForgetUser(id); err != nil {
			slog.Error("user removed, but their identity links stay recorded", "user", id, "err", err)
			continue
		}
	}
}

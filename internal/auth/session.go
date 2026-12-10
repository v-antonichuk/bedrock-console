package auth

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// Session is one logged-in browser. CSRF guards the few POST forms.
type Session struct {
	User    string
	CSRF    string
	Expires time.Time
}

// Sessions is an in-memory store; a restart logs everyone out, which is acceptable for one admin.
type Sessions struct {
	mu   sync.Mutex
	ttl  time.Duration
	now  func() time.Time
	byID map[string]Session
}

// NewSessions creates a store whose sessions live for ttl.
func NewSessions(ttl time.Duration) *Sessions {
	return &Sessions{ttl: ttl, now: time.Now, byID: map[string]Session{}}
}

func randomID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Create starts a session and returns its ID.
func (s *Sessions) Create(user string) (string, Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, sess := range s.byID {
		if now.After(sess.Expires) {
			delete(s.byID, id)
		}
	}
	id := randomID()
	sess := Session{User: user, CSRF: randomID(), Expires: now.Add(s.ttl)}
	s.byID[id] = sess
	return id, sess
}

// Get returns a live session.
func (s *Sessions) Get(id string) (Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byID[id]
	if !ok || s.now().After(sess.Expires) {
		delete(s.byID, id)
		return Session{}, false
	}
	return sess, true
}

// Delete ends a session.
func (s *Sessions) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byID, id)
}

// Limiter locks a client out after repeated failed logins.
type Limiter struct {
	mu       sync.Mutex
	max      int
	lockout  time.Duration
	now      func() time.Time
	failures map[string]*failure
}

type failure struct {
	count int
	until time.Time
}

// NewLimiter allows max failures per client before a lockout of the given length.
func NewLimiter(maxFailures int, lockout time.Duration) *Limiter {
	return &Limiter{max: maxFailures, lockout: lockout, now: time.Now, failures: map[string]*failure{}}
}

// Allowed reports whether the client may try to log in now.
func (l *Limiter) Allowed(client string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.failures[client]
	return !ok || f.count < l.max || l.now().After(f.until)
}

// Fail records a failed login.
func (l *Limiter) Fail(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.failures[client]
	if !ok || (f.count >= l.max && l.now().After(f.until)) {
		f = &failure{}
		l.failures[client] = f
	}
	f.count++
	if f.count >= l.max {
		f.until = l.now().Add(l.lockout)
	}
}

// Succeed clears a client's failures.
func (l *Limiter) Succeed(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, client)
}

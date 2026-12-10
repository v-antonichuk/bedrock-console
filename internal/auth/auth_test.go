package auth

import (
	"strings"
	"testing"
	"time"
)

func TestHashAndVerify(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected hash format %q", h)
	}
	if ok, err := VerifyPassword("correct horse battery", h); !ok || err != nil {
		t.Fatalf("right password rejected: %v %v", ok, err)
	}
	if ok, _ := VerifyPassword("wrong horse battery", h); ok {
		t.Fatal("wrong password accepted")
	}
	if ok, _ := VerifyPassword("correct horse battery", h+"\n"); !ok {
		t.Fatal("trailing newline in hash file must be tolerated")
	}
}

func TestHashRejectsShortPassword(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password hashed")
	}
}

func TestVerifyRejectsOtherFormats(t *testing.T) {
	for _, h := range []string{"", "$2y$10$abc", "$argon2i$v=19$m=1,t=1,p=1$AAAA$AAAA"} {
		if _, err := VerifyPassword("whatever-password", h); err == nil {
			t.Fatalf("accepted %q", h)
		}
	}
}

func TestSessionExpiry(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	s := NewSessions(time.Hour)
	s.now = func() time.Time { return now }
	id, sess := s.Create("admin")
	if len(id) != 64 || len(sess.CSRF) != 64 || id == sess.CSRF {
		t.Fatal("session ID and CSRF token must be distinct 256-bit values")
	}
	if _, ok := s.Get(id); !ok {
		t.Fatal("fresh session missing")
	}
	now = now.Add(61 * time.Minute)
	if _, ok := s.Get(id); ok {
		t.Fatal("expired session still valid")
	}
}

func TestLimiterLocksOutAndRecovers(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	l := NewLimiter(3, 10*time.Minute)
	l.now = func() time.Time { return now }
	for range 3 {
		if !l.Allowed("192.0.2.7") {
			t.Fatal("locked out too early")
		}
		l.Fail("192.0.2.7")
	}
	if l.Allowed("192.0.2.7") {
		t.Fatal("not locked out after 3 failures")
	}
	if !l.Allowed("192.0.2.8") {
		t.Fatal("other clients must not be affected")
	}
	now = now.Add(11 * time.Minute)
	if !l.Allowed("192.0.2.7") {
		t.Fatal("lockout did not expire")
	}
	l.Fail("192.0.2.7")
	if !l.Allowed("192.0.2.7") {
		t.Fatal("count must restart after a lockout expires")
	}
}

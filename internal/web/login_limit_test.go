package web

import (
	"testing"
	"time"
)

func TestLoginLimiterReservesBeforeVerification(t *testing.T) {
	var limiter loginLimiter
	now := time.Now()
	first, _ := limiter.reserve("first", now)
	second, _ := limiter.reserve("second", now)
	if first == nil || second == nil {
		t.Fatal("rejected logins below the global limit")
	}
	if finish, retry := limiter.reserve("third", now); finish != nil || retry != time.Second {
		t.Fatalf("parallel work was not bounded, retry=%s", retry)
	}
	first(false)
	second(false)
	for i := 1; i < maxLoginAttempts; i++ {
		finish, _ := limiter.reserve("first", now)
		if finish == nil {
			t.Fatalf("attempt %d rejected too early", i+1)
		}
		finish(false)
	}
	if finish, retry := limiter.reserve("first", now); finish != nil || retry != loginWindow {
		t.Fatalf("per-address limit did not apply, retry=%s", retry)
	}
	finish, _ := limiter.reserve("first", now.Add(loginWindow))
	if finish == nil {
		t.Fatal("expired window still blocked login")
	}
	finish(true)
}

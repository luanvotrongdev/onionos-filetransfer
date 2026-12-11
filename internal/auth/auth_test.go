package auth

import (
	"errors"
	"testing"
	"time"
)

func TestNewPIN(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		pin, err := NewPIN()
		if err != nil {
			t.Fatal(err)
		}
		if len(pin) != 6 {
			t.Fatalf("PIN %q is not 6 characters", pin)
		}
		for _, c := range pin {
			if c < '0' || c > '9' {
				t.Fatalf("PIN %q has a non-digit", pin)
			}
		}
		seen[pin] = true
	}
	if len(seen) < 45 {
		t.Errorf("only %d distinct PINs in 50 draws", len(seen))
	}
}

func TestLoginAndSession(t *testing.T) {
	a := New("123456")
	if a.Valid("") || a.Valid("nope") {
		t.Fatal("unknown token accepted")
	}
	tok, err := a.Login("123456")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Valid(tok) {
		t.Fatal("issued token rejected")
	}
	if _, err := a.Login("000000"); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("err = %v, want ErrWrongPIN", err)
	}
}

func TestLockoutEscalates(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	a := New("123456")
	a.now = func() time.Time { return now }

	for i := range freeAttempts {
		if _, err := a.Login("bad"); !errors.Is(err, ErrWrongPIN) {
			t.Fatalf("attempt %d: err = %v, want ErrWrongPIN", i+1, err)
		}
	}
	// Still unlocked: the right PIN works and clears the count.
	if _, err := a.Login("123456"); err != nil {
		t.Fatalf("correct PIN after %d failures: %v", freeAttempts, err)
	}

	for range freeAttempts + 1 {
		a.Login("bad")
	}
	var locked *LockedError
	if _, err := a.Login("123456"); !errors.As(err, &locked) {
		t.Fatalf("correct PIN while locked: err = %v, want LockedError", err)
	}
	if locked.RetryAfter != baseLock {
		t.Errorf("first lock = %v, want %v", locked.RetryAfter, baseLock)
	}

	now = now.Add(baseLock)
	if _, err := a.Login("bad"); !errors.Is(err, ErrWrongPIN) {
		t.Fatalf("after lock expired: err = %v, want ErrWrongPIN", err)
	}
	if _, err := a.Login("bad"); !errors.As(err, &locked) || locked.RetryAfter != 2*baseLock {
		t.Fatalf("second lock: err = %v, want LockedError of %v", err, 2*baseLock)
	}

	// The lock never grows past the cap.
	for range 30 {
		now = now.Add(maxLock)
		a.Login("bad")
	}
	if _, err := a.Login("bad"); !errors.As(err, &locked) || locked.RetryAfter > maxLock {
		t.Fatalf("lock after many failures: %v", err)
	}

	now = now.Add(maxLock)
	if _, err := a.Login("123456"); err != nil {
		t.Fatalf("correct PIN after lock expired: %v", err)
	}
}

func TestSessionsAreCapped(t *testing.T) {
	a := New("1")
	first, _ := a.Login("1")
	for range maxSessions {
		a.Login("1")
	}
	if len(a.sessions) > maxSessions {
		t.Errorf("%d sessions kept, cap is %d", len(a.sessions), maxSessions)
	}
	_ = first
}

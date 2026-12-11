// Package auth guards the server with the PIN shown on the device screen.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"
)

const (
	pinDigits = 6
	// freeAttempts wrong PINs are allowed before the lockout starts.
	freeAttempts = 4
	baseLock     = 30 * time.Second
	maxLock      = 10 * time.Minute
	maxSessions  = 32
)

var ErrWrongPIN = errors.New("wrong PIN")

// LockedError says how long until another attempt is accepted.
type LockedError struct{ RetryAfter time.Duration }

func (e *LockedError) Error() string {
	return fmt.Sprintf("too many wrong PINs; try again in %s", e.RetryAfter.Round(time.Second))
}

// Auth holds the PIN and the sessions it has granted. Everything is in
// memory: closing the app on the device ends every session.
type Auth struct {
	pin string
	now func() time.Time

	mu          sync.Mutex
	sessions    map[string]time.Time
	failures    int
	lockedUntil time.Time
}

// NewPIN returns a random 6-digit PIN.
func NewPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", pinDigits, n), nil
}

func New(pin string) *Auth {
	return &Auth{pin: pin, now: time.Now, sessions: map[string]time.Time{}}
}

// Login exchanges the PIN for a session token. The lockout is global rather
// than per client: with a 6-digit PIN, an attacker who can change address
// must not get a fresh allowance each time.
func (a *Auth) Login(pin string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := a.now()
	if now.Before(a.lockedUntil) {
		return "", &LockedError{RetryAfter: a.lockedUntil.Sub(now)}
	}
	if subtle.ConstantTimeCompare([]byte(pin), []byte(a.pin)) != 1 {
		a.failures++
		if a.failures > freeAttempts {
			lock := baseLock << min(a.failures-freeAttempts-1, 10)
			a.lockedUntil = now.Add(min(lock, maxLock))
		}
		return "", ErrWrongPIN
	}
	a.failures = 0

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw[:])
	if len(a.sessions) >= maxSessions {
		a.dropOldest()
	}
	a.sessions[token] = now
	return token, nil
}

// Valid reports whether token was issued by Login.
func (a *Auth) Valid(token string) bool {
	if token == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.sessions[token]
	return ok
}

func (a *Auth) dropOldest() {
	var oldest string
	var at time.Time
	for tok, t := range a.sessions {
		if oldest == "" || t.Before(at) {
			oldest, at = tok, t
		}
	}
	delete(a.sessions, oldest)
}

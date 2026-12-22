// Package pairing holds the one-time codes that pair a browser with the Host. vesta ui pair creates a code;
// POST /ui/api/pair consumes it. Codes live in memory, so a restart drops them.
package pairing

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

// TTL is how long a pairing code stays valid.
const TTL = 10 * time.Minute

type entry struct {
	name    string
	expires time.Time
}

// Codes is the table of pending pairing codes. Use New; the zero value is not usable.
type Codes struct {
	now   func() time.Time
	mu    sync.Mutex
	codes map[string]entry
}

// New returns an empty table. now supplies the clock; tests pass a fake.
func New(now func() time.Time) *Codes {
	return &Codes{now: now, codes: map[string]entry{}}
}

// HandoffTTL is how long a code a Host hands to its browser for a peer Host stays valid: the browser is sent to the
// peer at once, so it need not outlive the redirect.
const HandoffTTL = time.Minute

// Create returns a new code for name and its expiry. A code already pending for name is dropped, so asking
// again replaces it. Expired codes are swept.
func (c *Codes) Create(name string) (string, time.Time) { return c.CreateFor(name, TTL) }

// CreateFor is Create with a code that lives for ttl.
func (c *Codes) CreateFor(name string, ttl time.Duration) (string, time.Time) {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw) // crypto/rand.Read does not fail on supported platforms since Go 1.24
	code := base64.RawURLEncoding.EncodeToString(raw)

	now := c.now()
	expires := now.Add(ttl)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweep(now)
	for k, e := range c.codes {
		if e.name == name {
			delete(c.codes, k)
		}
	}
	c.codes[code] = entry{name: name, expires: expires}
	return code, expires
}

// Consume returns the name a code was created for and forgets the code, so a code works once. An unknown
// code returns false. An expired code is forgotten too and returns false.
func (c *Codes) Consume(code string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.codes[code]
	if !ok {
		return "", false
	}
	delete(c.codes, code)
	if !c.now().Before(e.expires) {
		return "", false
	}
	return e.name, true
}

// sweep drops expired codes. The caller holds mu.
func (c *Codes) sweep(now time.Time) {
	for k, e := range c.codes {
		if !now.Before(e.expires) {
			delete(c.codes, k)
		}
	}
}

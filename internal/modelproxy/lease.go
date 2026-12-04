package modelproxy

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"
)

// The sandbox entrance's leases. A sandboxed session reaches a model only with its lease's token, and the ledger
// takes who the caller is (session, sandbox, profile) from the lease, never from the request. Tokens are kept as
// their SHA-256, compared in constant time, and live LeaseTTL unless renewed.

// EntrancePort is the sandbox entrance's port on 127.0.0.1, beside StablePort.
const EntrancePort = 7387

const (
	// LeaseTTL is how long a lease lives unless renewed (on the wall clock); LeaseRenewEvery is how often its
	// holder renews it.
	LeaseTTL        = time.Minute
	LeaseRenewEvery = 10 * time.Second
)

// ErrUnknownLease is a renewal for a token that holds no live lease.
var ErrUnknownLease = errors.New("no lease for this session")

var sessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Lease is who a sandboxed caller is, as the launcher that started its session said.
type Lease struct {
	Session string `json:"session"`
	Sandbox string `json:"sandbox"`
	Profile string `json:"profile,omitempty"`
}

type held struct {
	lease   Lease
	digest  [sha256.Size]byte
	expires time.Time
}

// Leases is the entrance's lease table, one lease per session.
type Leases struct {
	mu        sync.Mutex
	bySession map[string]*held
}

// NewLeases is an empty table.
func NewLeases() *Leases { return &Leases{bySession: map[string]*held{}} }

// NewLeaseToken is a fresh lease token: 32 random bytes in hex. The launcher makes it and keeps it, so that it
// can put the same lease again after the proxy restarted; the sandbox holds only the token.
func NewLeaseToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

var leaseToken = regexp.MustCompile(`^[0-9a-f]{64}$`)

// leaseValue is what a lease token looks like, for a caller that has not been looked up yet.
var leaseValue = leaseToken

// ErrLeaseReplaced is a lease put again while its session holds a newer one: its holder's lease was replaced, and
// putting it back would undo that.
var ErrLeaseReplaced = errors.New("the session holds a newer lease; this one was replaced")

// Put stores l under token (from NewLeaseToken), expiring LeaseTTL after at. A session already holding a lease
// gets the new token; the old one stops working. A token another session holds is refused.
func (t *Leases) Put(l Lease, token string, at time.Time) error { return t.put(l, token, at, true) }

// PutAgain is Put for a lease its holder already put, put back after the proxy lost it (a restart): it only
// fills an empty slot, and is ErrLeaseReplaced while the session holds another live lease.
func (t *Leases) PutAgain(l Lease, token string, at time.Time) error {
	return t.put(l, token, at, false)
}

func (t *Leases) put(l Lease, token string, at time.Time, replace bool) error {
	at = at.Round(0) // the wall clock: a monotonic reading stops while the Mac sleeps
	switch {
	case !sessionID.MatchString(l.Session):
		return fmt.Errorf("a lease needs a session id, not %q", l.Session)
	case l.Sandbox == "":
		return errors.New("a lease names the sandbox its session runs in")
	case !leaseToken.MatchString(token):
		return errors.New("a lease token is 64 lowercase hex characters")
	}
	digest := sha256.Sum256([]byte(token))
	t.mu.Lock()
	defer t.mu.Unlock()
	for session, h := range t.bySession {
		if !at.Before(h.expires) {
			delete(t.bySession, session) // launchers that exited without ending their lease
		}
	}
	for session, h := range t.bySession {
		if session != l.Session && subtle.ConstantTimeCompare(h.digest[:], digest[:]) == 1 {
			return errors.New("this token holds another session's lease")
		}
	}
	if h, held := t.bySession[l.Session]; held && !replace && subtle.ConstantTimeCompare(h.digest[:], digest[:]) != 1 {
		return ErrLeaseReplaced
	}
	t.bySession[l.Session] = &held{lease: l, digest: digest, expires: at.Add(LeaseTTL)}
	return nil
}

// Lookup is the lease a token holds at time at. Anything but a live lease's exact token finds nothing.
func (t *Leases) Lookup(token string, at time.Time) (Lease, bool) {
	at = at.Round(0) // the wall clock, as expiries are
	if len(token) != 64 {
		return Lease{}, false
	}
	digest := sha256.Sum256([]byte(token))
	t.mu.Lock()
	defer t.mu.Unlock()
	var found *held
	for _, h := range t.bySession {
		if subtle.ConstantTimeCompare(h.digest[:], digest[:]) == 1 {
			found = h
		}
	}
	if found == nil || !at.Before(found.expires) {
		return Lease{}, false
	}
	return found.lease, true
}

// RenewToken makes token's lease live LeaseTTL after at. A token that is not a live lease's (expired, ended, or
// retired by a newer lease for its session) is ErrUnknownLease: its holder puts a lease again.
func (t *Leases) RenewToken(token string, at time.Time) error {
	at = at.Round(0) // the wall clock, as expiries are
	t.mu.Lock()
	defer t.mu.Unlock()
	session, h := t.byToken(token)
	if h == nil || !at.Before(h.expires) {
		if h != nil {
			delete(t.bySession, session) // an expired lease stays ended: its holder puts a new one
		}
		return ErrUnknownLease
	}
	h.expires = at.Add(LeaseTTL)
	return nil
}

// DeleteToken ends token's lease. A token that is not a live lease's ends nothing: a stale holder cannot end the
// lease that replaced its own.
func (t *Leases) DeleteToken(token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if session, h := t.byToken(token); h != nil {
		delete(t.bySession, session)
	}
}

// byToken is the session and lease token holds, compared in constant time; nil when none does.
func (t *Leases) byToken(token string) (string, *held) {
	if len(token) != 64 {
		return "", nil
	}
	digest := sha256.Sum256([]byte(token))
	var session string
	var found *held
	for s, h := range t.bySession {
		if subtle.ConstantTimeCompare(h.digest[:], digest[:]) == 1 {
			session, found = s, h
		}
	}
	return session, found
}

// deleteSession ends a session's lease whatever its token: what a restarted proxy's empty table amounts to.
func (t *Leases) deleteSession(session string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.bySession, session)
}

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
const EntrancePort = 7386

const (
	// LeaseTTL is how long a lease lives unless renewed; LeaseRenewEvery is how often its holder renews it.
	LeaseTTL        = 15 * time.Minute
	LeaseRenewEvery = 2 * time.Minute
)

// ErrUnknownLease is a renewal for a session that holds no lease.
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

// Put stores l under token (from NewLeaseToken), expiring LeaseTTL after at. A session already holding a lease
// gets the new token; the old one stops working.
func (t *Leases) Put(l Lease, token string, at time.Time) error {
	switch {
	case !sessionID.MatchString(l.Session):
		return fmt.Errorf("a lease needs a session id, not %q", l.Session)
	case l.Sandbox == "":
		return errors.New("a lease names the sandbox its session runs in")
	case !leaseToken.MatchString(token):
		return errors.New("a lease token is 64 lowercase hex characters")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for session, h := range t.bySession {
		if !at.Before(h.expires) {
			delete(t.bySession, session) // launchers that exited without ending their lease
		}
	}
	t.bySession[l.Session] = &held{lease: l, digest: sha256.Sum256([]byte(token)), expires: at.Add(LeaseTTL)}
	return nil
}

// Lookup is the lease a token holds at time at. Anything but a live lease's exact token finds nothing.
func (t *Leases) Lookup(token string, at time.Time) (Lease, bool) {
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

// Renew makes a session's lease live LeaseTTL after at.
func (t *Leases) Renew(session string, at time.Time) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	h, ok := t.bySession[session]
	if ok && !at.Before(h.expires) {
		// An expired lease stays ended: its launcher must put a new one.
		delete(t.bySession, session)
		ok = false
	}
	if !ok {
		return fmt.Errorf("%w: session %s", ErrUnknownLease, session)
	}
	h.expires = at.Add(LeaseTTL)
	return nil
}

// Delete ends a session's lease.
func (t *Leases) Delete(session string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.bySession, session)
}

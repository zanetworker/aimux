package sessioncontext

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zanetworker/aimux/internal/errcode"
	"github.com/zanetworker/aimux/internal/history"
)

// RefTTL is how long a catalog reference can be attached.
const RefTTL = 5 * time.Minute

// MaxCatalog is the most entries one catalog call returns.
const MaxCatalog = 50

// maxLabelBytes caps an entry's label.
const maxLabelBytes = 80

// Entry is one shared session as a client sees it: an opaque reference,
// a label that is a written title (never the first prompt), the project's
// alias and the session's last activity. Never a path, an id or a snippet.
type Entry struct {
	Ref     string    `json:"ref"`
	Label   string    `json:"label"`
	Project string    `json:"project"`
	Time    time.Time `json:"time"`
}

// Attachment is an attached session's context, ready to be framed as
// untrusted data in a prompt.
type Attachment struct {
	Label, Project, Text string
}

// Service is the catalog of shared sessions and their attachment.
type Service struct {
	Grants *GrantStore
	// Sessions lists this Mac's sessions of the local Claude Code store.
	Sessions func(ctx context.Context) ([]history.Session, error)
	// Root is that store's transcript folder; a session whose file is
	// elsewhere (archived, another machine's) is never eligible.
	Root    string
	Tail    Tail
	Scanner TextScanner
	// Search, if set, ranks the given sessions for a query, best first. It
	// must be keyword-only with refresh off (search.Service.KeywordIDs): no embedding
	// call may see a query about attached sessions.
	Search func(ctx context.Context, query string, limit int, ids []string) ([]string, error)
	Now    func() time.Time

	mu   sync.Mutex
	refs map[string]ref
}

type ref struct {
	session, client string
	expires         time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Eligible reports whether s may be shared at all: a local Claude Code
// session whose transcript is under root, not a subagent's, not automated
// or aimux's own analysis, not hidden, not a Wingman session.
func Eligible(s history.Session, root string) bool {
	if s.Provider != "claude" || root == "" || s.FilePath == "" {
		return false
	}
	f, rt := filepath.Clean(s.FilePath), filepath.Clean(root)
	if !strings.HasPrefix(f, rt+string(filepath.Separator)) || history.IsWingmanProjectDir(filepath.Base(filepath.Dir(f))) {
		return false
	}
	return history.Kinds(s)&(history.KindSubagent|history.KindAutomated|history.KindAnalyzer|history.KindHidden) == 0
}

// shared is every eligible session the grants cover, with its alias.
func (s *Service) shared(ctx context.Context) (map[string]history.Session, map[string]string, error) {
	gr, err := s.Grants.Load()
	if err != nil {
		return nil, nil, err
	}
	if len(gr.Projects)+len(gr.Sessions) == 0 {
		return nil, nil, nil
	}
	all, err := s.Sessions(ctx)
	if err != nil {
		return nil, nil, err
	}
	byID, alias := map[string]history.Session{}, map[string]string{}
	for _, x := range all {
		if !Eligible(x, s.Root) || !inStore(x.FilePath, s.Root) || !visible(x.FilePath) {
			continue
		}
		if a, ok := gr.Match(x); ok {
			if _, dup := byID[x.ID]; !dup {
				byID[x.ID], alias[x.ID] = x, a
			}
		}
	}
	return byID, alias, nil
}

// inStore reports whether the transcript at path is a regular file (not
// a link) whose real folder is under root's real folder: a link could
// point at an archived or excluded transcript.
func inStore(path, root string) bool {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return false
	}
	rt, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	return strings.HasPrefix(dir, rt+string(filepath.Separator))
}

// visible reports, from one strict read of the metadata sidecar, that a
// session is not hidden: no sidecar, or one that reads, parses and does
// not hide it. Discovery's own read (history.LoadMeta) treats an
// unreadable sidecar as empty and may be older than this one.
func visible(path string) bool {
	m, err := history.ReadMeta(path)
	return err == nil && !m.Hidden
}

// clean reports whether text may be shown: the scanner passes it whole.
func (s *Service) clean(text string) bool {
	reason, err := s.Scanner.Scan(text)
	return err == nil && reason == ""
}

// label is a written title (the owner's, /rename, aimux's or Claude
// Code's), never the first prompt. The whole title is scanned before it
// is cut; a flagged title, or none, gives a neutral label.
func (s *Service) label(x history.Session) string {
	if x.Title != "" || x.CustomTitle != "" || x.AITitle != "" {
		if t := history.ShownTitle(x); s.clean(t) {
			return history.Shorten(t, maxLabelBytes)
		}
	}
	return "Untitled session"
}

// project is the alias shown for a session, or a neutral one when the
// scanner flags it (a folder name can hold anything).
func (s *Service) project(alias string) string {
	if s.clean(alias) {
		return alias
	}
	return "project"
}

// Catalog lists up to limit shared sessions for client, newest first, or
// with a query the ones Search ranks for it, each under a fresh reference
// bound to client for RefTTL.
func (s *Service) Catalog(ctx context.Context, client, query string, limit int) ([]Entry, error) {
	limit = min(max(limit, 0), MaxCatalog)
	byID, alias, err := s.shared(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := byID[ids[i]], byID[ids[j]]
		if !a.LastActive.Equal(b.LastActive) {
			return a.LastActive.After(b.LastActive)
		}
		return ids[i] < ids[j]
	})
	if q := strings.TrimSpace(query); q != "" && len(ids) > 0 && limit > 0 {
		if s.Search == nil {
			return nil, errors.New("session search is not available")
		}
		if ids, err = s.Search(ctx, q, limit, ids); err != nil {
			return nil, err
		}
	}
	now := s.now()
	out := []Entry{}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	for _, id := range ids {
		if len(out) == limit {
			break
		}
		x, ok := byID[id]
		if !ok {
			continue // a search hit outside the shared set
		}
		r := newRef()
		if s.refs == nil {
			s.refs = map[string]ref{}
		}
		s.refs[r] = ref{session: id, client: client, expires: now.Add(RefTTL)}
		out = append(out, Entry{Ref: r, Label: s.label(x), Project: s.project(alias[id]), Time: x.LastActive})
	}
	return out, nil
}

func (s *Service) pruneLocked(now time.Time) {
	for k, r := range s.refs {
		if !now.Before(r.expires) {
			delete(s.refs, k)
		}
	}
}

func newRef() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read does not fail on supported platforms
	return "sc_" + hex.EncodeToString(b[:])
}

var (
	errExpired   = errors.New("reference unknown or expired")
	errNotShared = errors.New("session not shared")
)

// Attach resolves ref for client and extracts its session's context. The
// reference must be client's and unexpired (attachment_expired otherwise,
// one answer for every case); the session must still be shared and
// eligible (attachment_not_shared). Extraction errors are Extract's.
func (s *Service) Attach(ctx context.Context, refID, client string) (Attachment, error) {
	s.mu.Lock()
	r, ok := s.refs[refID]
	now := s.now()
	s.mu.Unlock()
	if !ok || r.client != client || !now.Before(r.expires) {
		return Attachment{}, errcode.Wrap(errcode.AttachmentExpired, errExpired)
	}
	byID, alias, err := s.shared(ctx)
	if err != nil {
		return Attachment{}, errcode.Wrap(errcode.AttachmentFailed, errors.New("shared sessions could not be read"))
	}
	x, ok := byID[r.session]
	if !ok {
		return Attachment{}, errcode.Wrap(errcode.AttachmentNotShared, errNotShared)
	}
	text, err := Extract(s.Tail, x, s.Scanner)
	if err != nil {
		return Attachment{}, err
	}
	return Attachment{Label: s.label(x), Project: s.project(alias[r.session]), Text: text}, nil
}

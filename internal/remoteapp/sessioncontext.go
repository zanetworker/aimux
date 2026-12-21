package remoteapp

import (
	"context"
	"os"
	"path/filepath"

	"github.com/zanetworker/aimux/internal/catalog"
	"github.com/zanetworker/aimux/internal/history"
	"github.com/zanetworker/aimux/internal/provider"
	"github.com/zanetworker/aimux/internal/search"
	"github.com/zanetworker/aimux/internal/sessioncontext"
)

// buildSessionContext is the session context service over the local
// Claude Code store (the only harness whose sessions can be shared today):
// grants in ~/.aimux/session-shares.json, the store's transcript folder as
// the eligibility root, keyword-only search with refresh off over reader,
// and a scanner that also knows this process's secret environment. Nil
// when no provider is a Claude store with a transcript folder.
func buildSessionContext(home string, ps []catalog.Provider, reader *search.Service) *sessioncontext.Service {
	for _, p := range ps {
		root, ok := p.Store.(provider.TranscriptRoot)
		if !ok || p.Store.Name() != "claude" {
			continue
		}
		store := p.Store
		svc := &sessioncontext.Service{
			Grants:  &sessioncontext.GrantStore{Path: filepath.Join(home, ".aimux", "session-shares.json")},
			Root:    root.TranscriptsDir(),
			Tail:    store,
			Scanner: sessioncontext.NewScanner(os.Environ()),
			Sessions: func(context.Context) ([]history.Session, error) {
				return store.Sessions(history.DiscoverOpts{Provider: "claude"})
			},
		}
		if reader != nil {
			svc.Search = reader.KeywordIDs
		}
		return svc
	}
	return nil
}

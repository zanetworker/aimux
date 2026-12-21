package search

import "context"

// KeywordIDs ranks the sessions in ids for query by keyword only, on the
// index as the last refresh left it: it never refreshes the index and
// never calls the embedder, so a query (and the sessions it is about)
// reaches no embedding API and makes the index read no file. A nil or
// empty ids finds nothing. It returns session ids, best first.
func (s *Service) KeywordIDs(ctx context.Context, query string, limit int, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rs, _, err := s.Query(ctx, query, QueryOpts{Mode: ModeKeyword, Limit: limit, IncludeAutomated: true, NoRefresh: true, IDs: ids})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.SessionID)
	}
	return out, nil
}

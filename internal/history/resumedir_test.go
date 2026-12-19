package history

import "testing"

// ResumeDir is the folder recorded in the session, else the one rebuilt from its folder name.
func TestSession_ResumeDir(t *testing.T) {
	for _, tc := range []struct {
		s    Session
		want string
	}{
		{Session{Cwd: "/work/my-app", Project: "/work/my/app"}, "/work/my-app"},
		{Session{Project: "/work/my/app"}, "/work/my/app"},
		{Session{}, ""},
	} {
		if got := tc.s.ResumeDir(); got != tc.want {
			t.Errorf("ResumeDir(%+v) = %q, want %q", tc.s, got, tc.want)
		}
	}
}

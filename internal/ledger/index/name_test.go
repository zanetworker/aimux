package index

import "testing"

// Each schema version has its own file, so a build of another version never rebuilds this one's index.
func TestName_CarriesTheSchemaVersion(t *testing.T) {
	if want := "index-v" + schemaVersion + ".db"; Name != want || Name == "index.db" {
		t.Errorf("Name %q, want %q", Name, want)
	}
}

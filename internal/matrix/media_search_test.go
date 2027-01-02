//go:build goolm && sqlite_fts5

package matrix

import "testing"

func TestParseMatrixWorkspaceSearch(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		wantTerms []string
		wantRoom  string
		wantErr   string
	}{
		{name: "plain terms", query: "hello world", wantTerms: []string{"hello", "world"}},
		{name: "in room", query: "in:#general hello", wantTerms: []string{"hello"}, wantRoom: "general"},
		{name: "url kept", query: "https://example.com", wantTerms: []string{"https://example.com"}},
		{name: "time kept", query: "10:30 standup", wantTerms: []string{"10:30", "standup"}},
		{name: "matrix id kept", query: "@alice:matrix.org", wantTerms: []string{"@alice:matrix.org"}},
		{name: "unsupported from", query: "from:alice hello", wantErr: `unsupported search filter "from:alice"`},
		{name: "empty after filter", query: "in:#general", wantErr: "search query is empty"},
		{name: "empty", query: "   ", wantErr: "search query is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseMatrixWorkspaceSearch(tt.query)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("err=%v want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.roomFilter != tt.wantRoom {
				t.Fatalf("roomFilter=%q want %q", got.roomFilter, tt.wantRoom)
			}
			if len(got.terms) != len(tt.wantTerms) {
				t.Fatalf("terms=%v want %v", got.terms, tt.wantTerms)
			}
			for i := range got.terms {
				if got.terms[i] != tt.wantTerms[i] {
					t.Fatalf("terms=%v want %v", got.terms, tt.wantTerms)
				}
			}
		})
	}
}

func TestMatrixSearchTermQuery(t *testing.T) {
	got := matrixSearchTermQuery([]string{`hello`, `he"llo`})
	want := `"hello"* "he""llo"*`
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

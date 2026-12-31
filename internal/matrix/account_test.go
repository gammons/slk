//go:build goolm && sqlite_fts5

package matrix

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/rs/zerolog"
)

func TestImportKeys_InvalidExport(t *testing.T) {
	b, err := Open(filepath.Join(t.TempDir(), "matrix.db"), bytes.Repeat([]byte{1}, 32), zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Stop()

	_, _, err = b.ImportKeys(context.Background(), "pass", []byte("not an export"))
	if err == nil {
		t.Fatal("expected error for invalid export data")
	}
	if err.Error() == "encryption is not available" {
		t.Fatalf("test did not reach key import: %v", err)
	}
}

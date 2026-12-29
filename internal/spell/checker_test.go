package spell

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// mustLoad loads a checker that is expected to have no problems.
func mustLoad(t *testing.T, language, wordFile string) *Checker {
	t.Helper()
	c, wordErr, err := Load(language, wordFile)
	if err != nil || wordErr != nil {
		t.Fatalf("Load(%q, %q): err %v, wordErr %v", language, wordFile, err, wordErr)
	}
	return c
}

func assertSpelling(t *testing.T, c *Checker, right, wrong string) {
	t.Helper()
	for _, w := range strings.Fields(right) {
		if !c.Spell(w) {
			t.Errorf("%q flagged", w)
		}
	}
	for _, w := range strings.Fields(wrong) {
		if c.Spell(w) {
			t.Errorf("%q accepted", w)
		}
	}
}

func TestBundledEnglish(t *testing.T) {
	assertSpelling(t, mustLoad(t, "en_US", ""),
		"hello walked don't don’t Monday well-known repo Repo config café workspace's",
		"helo recieve teh definately seperate")
}

// Hunspell gives 's only to the nouns it knows; the added words need it
// too. A wrong word stays wrong with it.
func TestEnglishPossessives(t *testing.T) {
	file := writeFile(t, filepath.Join(t.TempDir(), "dictionary.txt"), "flumox\n")
	assertSpelling(t, mustLoad(t, "en_US", file),
		"workspace's repo's repo’s flumox's", "helo's helo’s")
}

func TestUserWords(t *testing.T) {
	file := writeFile(t, filepath.Join(t.TempDir(), "dictionary.txt"), "flumox\n")
	assertSpelling(t, mustLoad(t, "en_US", file), "flumox Flumox hello", "flumoxx helo")
}

func TestMissingUserWordsIsFine(t *testing.T) {
	mustLoad(t, "en_US", filepath.Join(t.TempDir(), "none.txt"))
}

func TestUnreadableUserWordsStillChecks(t *testing.T) {
	c, wordErr, err := Load("en_US", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if wordErr == nil {
		t.Error("no error for a word file that is a directory")
	}
	assertSpelling(t, c, "hello repo", "helo")
}

func TestDictionaryByPath(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "xx.aff"), "SET UTF-8\n")
	writeFile(t, filepath.Join(dir, "xx.dic"), "1\nblorp\n")
	// Not English, so the bundled English words do not apply.
	assertSpelling(t, mustLoad(t, filepath.Join(dir, "xx"), ""), "blorp", "hello repo")
}

func TestDictionaryByName(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "xx.aff"), "SET UTF-8\n")
	writeFile(t, filepath.Join(dir, "xx.dic"), "1\nblorp\n")
	t.Setenv("DICPATH", dir)
	assertSpelling(t, mustLoad(t, "xx", ""), "blorp", "hello")
}

func TestLatin1Dictionary(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "xx.aff"), "SET ISO8859-1\n")
	writeFile(t, filepath.Join(dir, "xx.dic"), "1\ncaf\xe9\n")
	assertSpelling(t, mustLoad(t, filepath.Join(dir, "xx"), ""), "café", "cafe")
}

// Italian's dictionary, for one, doesn't map the curly apostrophe.
func TestCurlyApostropheInAnyDictionary(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "xx.aff"), "SET UTF-8\n")
	writeFile(t, filepath.Join(dir, "xx.dic"), "1\ndell'anno\n")
	assertSpelling(t, mustLoad(t, filepath.Join(dir, "xx"), ""),
		"dell'anno dell’anno", "dell'ano dell’ano")
}

func TestChatWords(t *testing.T) {
	assertSpelling(t, mustLoad(t, "en_US", ""),
		"pls plz idk tbh afaik iirc lgtm ack creds impl deps signin pre-commit naïve résumé façade fiancé cliché voilà", "")
}

func TestMissingDictionary(t *testing.T) {
	_, _, err := Load("zz_ZZ", "")
	if err == nil || !strings.Contains(err.Error(), "zz_ZZ") {
		t.Errorf("err = %v, want one naming zz_ZZ", err)
	}
}

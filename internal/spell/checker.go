// Package spell checks the spelling of words against a Hunspell
// dictionary. It is the only package that knows which library does it
// (go-hunspell), so the library can be replaced here.
package spell

import (
	"bytes"
	"compress/gzip"
	"embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	gohunspell "github.com/documatrix/go-hunspell"
)

// data holds the US English dictionary and extra.txt, chat and software
// words it lacks, with the licences of what slk bundles for this.
//
//go:embed data
var data embed.FS

// bundledLanguage is the dictionary slk carries. It is always read from
// data, so every install checks it alike.
const bundledLanguage = "en_US"

// Checker says whether words are spelled correctly.
type Checker struct {
	c       *gohunspell.Checker
	english bool
}

// Spell reports whether word is correct.
func (c *Checker) Spell(word string) bool {
	if c.c.Spell(word) {
		return true
	}
	// Only some dictionaries know the curly apostrophe.
	if straight := strings.ReplaceAll(word, "’", "'"); straight != word {
		word = straight
		if c.c.Spell(word) {
			return true
		}
	}
	if !c.english {
		return false
	}
	// The dictionary lists which of its nouns take 's, but the words
	// added to it take it as well.
	stem, ok := strings.CutSuffix(word, "'s")
	return ok && c.c.Spell(stem)
}

// Load opens the dictionary for language: "en_US" is bundled, and
// anything else is an installed Hunspell dictionary's name or the path of
// one, without its extension. The words in wordFile, one per line, count
// as correct too. The file may be missing; if it can't be read, wordErr
// says why and the checker works without it.
func Load(language, wordFile string) (c *Checker, wordErr, err error) {
	dict, err := openDictionary(language)
	if err != nil {
		return nil, nil, err
	}
	checker := gohunspell.NewChecker(dict)
	english := strings.HasPrefix(filepath.Base(language), "en")

	if english {
		f, err := data.Open("data/extra.txt")
		if err != nil {
			return nil, nil, err
		}
		defer f.Close()
		extra, err := gohunspell.NewWordList(f)
		if err != nil {
			return nil, nil, err
		}
		checker.AddWordList(extra)
	}

	if wordFile != "" {
		words, err := gohunspell.NewWordListFile(wordFile)
		switch {
		case err == nil:
			checker.AddWordList(words)
		case !errors.Is(err, os.ErrNotExist):
			wordErr = err
		}
	}
	return &Checker{c: checker, english: english}, wordErr, nil
}

func openDictionary(language string) (*gohunspell.Dictionary, error) {
	if language == bundledLanguage {
		aff, err := unzip("data/en_US.aff.gz")
		if err != nil {
			return nil, err
		}
		dic, err := unzip("data/en_US.dic.gz")
		if err != nil {
			return nil, err
		}
		return gohunspell.OpenBytes(aff, dic)
	}
	aff, dic, err := gohunspell.Find(language)
	if err != nil {
		return nil, fmt.Errorf("no Hunspell dictionary %q found", language)
	}
	return gohunspell.Open(aff, dic)
}

func unzip(name string) ([]byte, error) {
	raw, err := data.ReadFile(name)
	if err != nil {
		return nil, err
	}
	r, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

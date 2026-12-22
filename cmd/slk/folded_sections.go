package main

import (
	"log"

	"github.com/gammons/slk/internal/cache"
)

// foldedSections returns the sidebar sections the user folded or unfolded
// in earlier sessions, and the function that records the next one. Both
// are nil with [sidebar] start_collapsed, which starts every section
// collapsed whatever the last session did.
func foldedSections(db *cache.DB, startCollapsed bool) (map[string]bool, func(section string, folded bool)) {
	if startCollapsed {
		return nil, nil
	}
	folded, err := db.SectionsCollapsed()
	if err != nil {
		log.Printf("Warning: %v", err)
	}
	return folded, func(section string, folded bool) {
		if err := db.SetSectionCollapsed(section, folded); err != nil {
			log.Printf("Warning: %v", err)
		}
	}
}

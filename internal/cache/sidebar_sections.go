package cache

import "fmt"

// SetSectionCollapsed records whether the user left a sidebar section
// collapsed. section is what the sidebar keys the section by: Slack's
// section ID, or the name of a section from config.
func (db *DB) SetSectionCollapsed(section string, collapsed bool) error {
	_, err := db.conn.Exec(`
		INSERT INTO sidebar_sections (section, collapsed) VALUES (?, ?)
		ON CONFLICT(section) DO UPDATE SET collapsed = excluded.collapsed`,
		section, collapsed)
	if err != nil {
		return fmt.Errorf("saving sidebar section: %w", err)
	}
	return nil
}

// SectionsCollapsed returns the saved state of every section the user has
// ever toggled.
func (db *DB) SectionsCollapsed() (map[string]bool, error) {
	rows, err := db.conn.Query(`SELECT section, collapsed FROM sidebar_sections`)
	if err != nil {
		return nil, fmt.Errorf("listing sidebar sections: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var section string
		var collapsed bool
		if err := rows.Scan(&section, &collapsed); err != nil {
			return nil, fmt.Errorf("scanning sidebar section: %w", err)
		}
		out[section] = collapsed
	}
	return out, rows.Err()
}

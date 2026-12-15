package browserbridge

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed extension/background.js extension/popup.html extension/popup.js extension/popup.css extension/manifest.chrome.json extension/manifest.firefox.json
var extensionFS embed.FS

// ExtensionPaths are the unpacked extension directories written by
// InstallExtension.
type ExtensionPaths struct {
	Chrome  string
	Firefox string
}

var extensionFiles = []string{"background.js", "popup.html", "popup.js", "popup.css"}

// InstallExtension writes the embedded browser extension into per-browser
// directories under dir. Load dir/chrome in chrome://extensions (Developer
// mode, Load unpacked) and dir/firefox/manifest.json through about:debugging
// (or package and sign it for a permanent Firefox install).
func InstallExtension(dir string) (ExtensionPaths, error) {
	paths := ExtensionPaths{
		Chrome:  filepath.Join(dir, "chrome"),
		Firefox: filepath.Join(dir, "firefox"),
	}
	for target, manifest := range map[string]string{
		paths.Chrome:  "extension/manifest.chrome.json",
		paths.Firefox: "extension/manifest.firefox.json",
	} {
		if err := os.MkdirAll(target, 0o755); err != nil {
			return ExtensionPaths{}, fmt.Errorf("creating extension directory: %w", err)
		}
		man, err := extensionFS.ReadFile(manifest)
		if err != nil {
			return ExtensionPaths{}, fmt.Errorf("reading embedded manifest: %w", err)
		}
		if err := os.WriteFile(filepath.Join(target, "manifest.json"), man, 0o644); err != nil {
			return ExtensionPaths{}, fmt.Errorf("writing manifest: %w", err)
		}
		for _, name := range extensionFiles {
			data, err := extensionFS.ReadFile("extension/" + name)
			if err != nil {
				return ExtensionPaths{}, fmt.Errorf("reading embedded extension file: %w", err)
			}
			if err := os.WriteFile(filepath.Join(target, name), data, 0o644); err != nil {
				return ExtensionPaths{}, fmt.Errorf("writing extension file: %w", err)
			}
		}
	}
	return paths, nil
}

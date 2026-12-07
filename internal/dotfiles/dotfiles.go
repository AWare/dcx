// Package dotfiles finds the dotfiles checkout a tool belongs to.
package dotfiles

import (
	"os"
	"path/filepath"
)

// dir is the checkout the tool was built from, set by build.sh with -ldflags -X,
// so tools find it without $DOTFILES (e.g. when run outside Fish). Release
// builds leave it empty.
var dir string

// Dir is $DOTFILES, else the checkout the tool was built from, else the one
// install.sh linked ~/.config/mise into ("" if none of those).
func Dir() string {
	if d := os.Getenv("DOTFILES"); d != "" {
		return d
	}
	if dir != "" {
		return dir
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		home, _ := os.UserHomeDir()
		config = filepath.Join(home, ".config")
	}
	if mise, err := filepath.EvalSymlinks(filepath.Join(config, "mise")); err == nil && mise != filepath.Join(config, "mise") {
		return filepath.Dir(mise)
	}
	return ""
}

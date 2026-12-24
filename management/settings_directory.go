package management

import (
	"errors"
	"os"
)

// SettingsDirectory returns the directory a project loads its settings from:
// that of the nearest .godjango file at or above the working directory, else the
// working directory itself, so that a compiled program starts without the source
// tree.
func SettingsDirectory() (string, error) {
	working, err := os.Getwd()
	if err != nil {
		return "", err
	}
	root, err := DiscoverProject(working)
	if errors.Is(err, ErrProjectNotFound) {
		return working, nil
	}
	return root, err
}

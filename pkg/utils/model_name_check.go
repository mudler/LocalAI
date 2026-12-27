package utils

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrInvalidModelName marks a model name that does not name something inside
// the models directory. It is a client error.
var ErrInvalidModelName = errors.New("invalid model name")

// ValidateModelName checks a model name that is about to be joined to the
// models directory: it must be relative and stay inside it. "org/model",
// "name:tag" and files in subdirectories pass.
//
// filepath.IsLocal is not used because it refuses every name with a colon on
// Windows, and "name:tag" is a common model name.
func ValidateModelName(name string) error {
	slashed := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(slashed, "/") || hasDrivePrefix(slashed) {
		return fmt.Errorf("%w %q: it must be relative to the models directory", ErrInvalidModelName, name)
	}
	return ValidateModelFile(name)
}

// ValidateModelFile checks the file name of a model configuration. It is
// weaker than ValidateModelName: joining an absolute name to the models
// directory keeps it inside, so only parent segments are refused.
func ValidateModelFile(name string) error {
	slashed := strings.ReplaceAll(name, `\`, "/")
	if strings.ContainsRune(name, 0) || slices.Contains(strings.Split(slashed, "/"), "..") {
		return fmt.Errorf("%w %q: it must stay inside the models directory", ErrInvalidModelName, name)
	}
	return nil
}

// hasDrivePrefix reports whether a slash-separated name starts like "C:/".
func hasDrivePrefix(name string) bool {
	return len(name) >= 3 && name[1] == ':' && name[2] == '/' &&
		(name[0]|0x20) >= 'a' && (name[0]|0x20) <= 'z'
}

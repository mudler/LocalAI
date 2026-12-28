package instancejoin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// identityFile holds the ID of an instance, in its data path. It is not a
// secret: a share link carries it, and a worker reports it in a label. The
// data path can be the models directory, and the model list skips .txt files.
const identityFile = "instance-id.txt"

// LabelInstance is the label of a node that is a LocalAI instance which
// joined: its value is the ID of that instance.
const LabelInstance = "node.instance"

// Identity returns the ID of the instance whose data path this is, and makes
// one at the first call. The ID stays the same across restarts, which the loop
// checks need: an instance that restarts is the same instance.
func Identity(dataPath string) (string, error) {
	if dataPath == "" {
		return "", errors.New("no data path: the instance has no identity to join with")
	}
	path := filepath.Join(dataPath, identityFile)
	raw, err := os.ReadFile(path)
	if err == nil {
		id := strings.TrimSpace(string(raw))
		if _, perr := uuid.Parse(id); perr == nil {
			return id, nil
		}
		return "", fmt.Errorf("the instance ID in %s is not valid; delete the file to make a new one", path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("reading the instance ID: %w", err)
	}
	if err := os.MkdirAll(dataPath, 0o750); err != nil {
		return "", fmt.Errorf("creating the data path: %w", err)
	}
	id := uuid.NewString()
	// O_EXCL: another caller that made one first wins, and both read it.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return Identity(dataPath)
	}
	if err != nil {
		return "", fmt.Errorf("storing the instance ID: %w", err)
	}
	if _, err := f.WriteString(id + "\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("storing the instance ID: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("storing the instance ID: %w", err)
	}
	return id, nil
}

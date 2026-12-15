// Package logging writes structured logs to a file, because a desktop app has
// no terminal its user can read.
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
)

const maxBytes = 5 << 20

// Open returns a logger writing to <dir>/app.log and stderr. The previous file
// is kept as app.log.1 once it passes 5 MB.
func Open(dir string) (*slog.Logger, io.Closer, error) {
	path := filepath.Join(dir, "app.log")
	if info, err := os.Stat(path); err == nil && info.Size() > maxBytes {
		if err := os.Rename(path, path+".1"); err != nil {
			return nil, nil, fmt.Errorf("rotate the log: %w", err)
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("open the log: %w", err)
	}
	// The file comes first: a windowed Windows build has no stderr to write to.
	return slog.New(slog.NewTextHandler(io.MultiWriter(file, os.Stderr), nil)), file, nil
}

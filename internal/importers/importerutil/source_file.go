package importerutil

import (
	"context"
	"os"
	"syscall"
	"time"

	"github.com/c3-oss/prosa/pkg/importer"
)

// settleTime is longer than the clock steps of file systems. Two writes in one step can
// leave the same time and size, so a file that changed just now is read again next time.
const settleTime = 2 * time.Second

// sourceFile is a source file as it is on disk now. When it is unchanged, it has the
// session and the hash from the last time it was read.
type sourceFile struct {
	importer.SourceFile
	files     importer.SourceFiles // nil when the file cannot be remembered
	unchanged bool
}

func lookAt(ctx context.Context, cfg SingleFileConfig) sourceFile {
	files, ok := cfg.Sink.(importer.SourceFiles)
	if !ok {
		return sourceFile{}
	}
	info, err := os.Stat(cfg.Path)
	if err != nil || time.Since(info.ModTime()) < settleTime {
		return sourceFile{}
	}
	sys, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return sourceFile{}
	}
	now := sourceFile{files: files, SourceFile: importer.SourceFile{Inode: sys.Ino, Size: info.Size(), ModTime: info.ModTime()}}
	if cfg.Opts.Overwrite {
		return now
	}
	seen, found, err := files.SourceFile(ctx, cfg.Path)
	if err == nil && found && seen.Inode == now.Inode && seen.Size == now.Size && seen.ModTime.Equal(now.ModTime) {
		now.SourceFile, now.unchanged = seen, true
	}
	return now
}

func (f sourceFile) remember(ctx context.Context, cfg SingleFileConfig, res importer.ImportResult) {
	if f.files == nil {
		return
	}
	f.SessionID, f.Hash = res.SessionID, res.RawHash
	if err := f.files.RecordSourceFile(ctx, cfg.Path, f.SourceFile); err != nil {
		Logger(cfg.Opts).WarnContext(ctx, "the next sync reads this file again", "path", cfg.Path, "err", err)
	}
}

package accounts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrMediaDirOffline means a media folder cannot take files right now: the
// NAS or drive it lives on is not connected, or the path leads nowhere.
// Writing anyway would either fail on every file or, worse, quietly fill a
// leftover local folder where the share used to be mounted.
var ErrMediaDirOffline = errors.New("media folder is not reachable")

// mediaDirTimeout bounds one look at a folder. A network share that dropped
// without unmounting can block a stat for a minute or more; that is an
// offline folder, not a reason to stall a sync or the dashboard.
const mediaDirTimeout = 3 * time.Second

// CheckMediaDir reports whether dir can take downloads right now, without
// changing anything on disk. A folder that does not exist yet passes only
// when EnsureMediaDir would create it.
func CheckMediaDir(dir string) error {
	_, err := inspectMediaDir(dir)
	return err
}

// EnsureMediaDir is CheckMediaDir that also creates a missing folder when
// that is safe — the only way a media folder ever gets created.
func EnsureMediaDir(dir string) error {
	create, err := inspectMediaDir(dir)
	if err != nil || !create {
		return err
	}
	if filepath.IsAbs(dir) {
		err = os.Mkdir(dir, 0o755)
	} else {
		err = os.MkdirAll(dir, 0o755)
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: %s: %v", ErrMediaDirOffline, dir, err)
	}
	return nil
}

// inspectMediaDir decides whether dir is usable as it stands, or usable once
// created. A relative path sits inside TBD's own folder, which is always
// local, so any missing levels can be made. An absolute path gets at most its
// last level made, and only when the folder holding it is there: a missing
// parent is what an unmounted NAS looks like, and recreating the chain would
// put the archive on the wrong disk.
func inspectMediaDir(dir string) (create bool, err error) {
	if dir == "" {
		return false, fmt.Errorf("%w: no folder is set", ErrMediaDirOffline)
	}

	info, err := statWithTimeout(dir)
	if err == nil {
		if !info.IsDir() {
			return false, fmt.Errorf("%w: %s is a file, not a folder", ErrMediaDirOffline, dir)
		}
		return false, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("%w: %s: %v", ErrMediaDirOffline, dir, err)
	}
	if !filepath.IsAbs(dir) {
		return true, nil
	}

	parent := filepath.Dir(dir)
	if info, err := statWithTimeout(parent); err != nil || !info.IsDir() {
		return false, fmt.Errorf("%w: %s does not exist", ErrMediaDirOffline, parent)
	}
	return true, nil
}

// OfflineReason is the part of a CheckMediaDir error worth showing a person:
// what is missing, without the sentinel's prefix.
func OfflineReason(err error) string {
	if err == nil {
		return ""
	}
	return strings.TrimPrefix(err.Error(), ErrMediaDirOffline.Error()+": ")
}

var errStatTimeout = errors.New("timed out waiting for it to answer")

func statWithTimeout(path string) (fs.FileInfo, error) {
	type result struct {
		info fs.FileInfo
		err  error
	}
	done := make(chan result, 1)
	go func() {
		info, err := os.Stat(path)
		done <- result{info, err}
	}()

	timer := time.NewTimer(mediaDirTimeout)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.info, r.err
	case <-timer.C:
		return nil, errStatTimeout
	}
}

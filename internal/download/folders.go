package download

import (
	"slices"
	"sync"

	"twitter-bookmarks-downloader/internal/accounts"
	"twitter-bookmarks-downloader/internal/config"
	"twitter-bookmarks-downloader/internal/logx"
)

// offlineFolders is a snapshot of the media folders that cannot take files
// right now, and of whose downloads are waiting on them.
type offlineFolders struct {
	dirs     []string
	reasons  map[string]error
	accounts []string // accounts whose folder is offline
	fallback bool     // the global default is offline: covers tweets with no account on record
}

func (o offlineFolders) any() bool {
	return len(o.dirs) > 0 || o.fallback
}

// checkFolders looks at every account's media folder once.
func checkFolders() offlineFolders {
	o := offlineFolders{reasons: map[string]error{}}
	checked := map[string]bool{} // dir → offline
	isOffline := func(dir string) bool {
		offline, seen := checked[dir]
		if !seen {
			if err := accounts.CheckMediaDir(dir); err != nil {
				offline = true
				o.reasons[dir] = err
			}
			checked[dir] = offline
		}
		return offline
	}

	rows := accounts.All()
	for _, row := range rows {
		dir := accounts.MediaDir(row.ID)
		if !isOffline(dir) {
			continue
		}
		o.accounts = append(o.accounts, row.ID)
		if !slices.Contains(o.dirs, dir) {
			o.dirs = append(o.dirs, dir)
		}
	}
	fallback := config.Current().MediaDir
	if isOffline(fallback) {
		o.fallback = true
		// Only worth naming when nothing else is: with accounts on record,
		// every tweet already has a folder of its own.
		if len(rows) == 0 && !slices.Contains(o.dirs, fallback) {
			o.dirs = append(o.dirs, fallback)
		}
	}
	return o
}

var (
	offlineMu   sync.Mutex
	offlineSeen = map[string]bool{}
)

// noteFolderChanges logs a folder once as it goes offline and once as it
// comes back, rather than on every tick in between.
func noteFolderChanges(o offlineFolders) {
	offlineMu.Lock()
	defer offlineMu.Unlock()

	for _, dir := range o.dirs {
		if offlineSeen[dir] {
			continue
		}
		offlineSeen[dir] = true
		logx.Warnf("Media folder %s is not reachable (%s) — its downloads wait until it is connected again", dir, accounts.OfflineReason(o.reasons[dir]))
	}
	for dir := range offlineSeen {
		if slices.Contains(o.dirs, dir) {
			continue
		}
		delete(offlineSeen, dir)
		// A folder can also leave the set because no account uses it any more.
		if accounts.CheckMediaDir(dir) == nil {
			logx.Infof("Media folder %s is reachable again — resuming its downloads", dir)
		}
	}
}

package download

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"twitter-bookmarks-downloader/internal/accounts"
	"twitter-bookmarks-downloader/internal/config"
	"twitter-bookmarks-downloader/internal/store"
)

func TestProcessQueueDoesNotMarkDisabledImagesDownloaded(t *testing.T) {
	originalDB := store.DB
	t.Cleanup(func() {
		store.DB = originalDB
	})

	t.Cleanup(config.SwapForTest(config.Config{
		MediaDir:       t.TempDir(),
		DownloadVideos: true,
		DownloadImages: false,
	}))
	require.NoError(t, store.Init(":memory:"))

	tweet := store.TweetModel{
		ID:         "tweet-1",
		ScreenName: "alice",
		CreatedAt:  time.Now(),
		Media: []store.MediaModel{
			{
				ID:      "media-1",
				TweetID: "tweet-1",
				Type:    "photo",
				URL:     "https://pbs.twimg.com/media/test.jpg",
			},
		},
	}
	require.NoError(t, store.DB.Create(&tweet).Error)

	ProcessQueue()

	var media store.MediaModel
	require.NoError(t, store.DB.First(&media, "id = ?", "media-1").Error)
	assert.False(t, media.Downloaded)
	assert.False(t, media.Failed)
	assert.Equal(t, 0, media.RetryCount)
}

// Download settings are per account: one account can have videos off while
// another keeps them on, and the queue has to respect both at once.
func TestPendingQueueFollowsAccountSettings(t *testing.T) {
	originalDB := store.DB
	t.Cleanup(func() {
		store.DB = originalDB
	})

	t.Cleanup(config.SwapForTest(config.Config{
		MediaDir:       t.TempDir(),
		DownloadVideos: true,
		DownloadImages: true,
	}))
	require.NoError(t, store.Init(":memory:"))

	require.NoError(t, store.DB.Create(&[]store.AccountModel{
		{ID: "keeps-video", DownloadVideos: true, DownloadImages: true},
		{ID: "no-video", DownloadVideos: false, DownloadImages: true},
	}).Error)
	require.NoError(t, accounts.Load())

	tweets := []store.TweetModel{
		{
			ID: "t1", AccountID: "keeps-video", ScreenName: "alice", CreatedAt: time.Now(),
			Media: []store.MediaModel{
				{ID: "video-on", TweetID: "t1", Type: "video", URL: "https://video.twimg.com/a.mp4"},
				{ID: "photo-on", TweetID: "t1", Type: "photo", URL: "https://pbs.twimg.com/a.jpg"},
			},
		},
		{
			ID: "t2", AccountID: "no-video", ScreenName: "bob", CreatedAt: time.Now(),
			Media: []store.MediaModel{
				{ID: "video-off", TweetID: "t2", Type: "video", URL: "https://video.twimg.com/b.mp4"},
				{ID: "photo-still-on", TweetID: "t2", Type: "photo", URL: "https://pbs.twimg.com/b.jpg"},
				// Unknown types must land on the same side of the fence as
				// ShouldDownloadFor: a row the query returns but the worker
				// refuses would wedge every Limit(5) batch forever.
				{ID: "mystery-mp4-off", TweetID: "t2", Type: "mystery", URL: "https://video.twimg.com/c.mp4?tag=1"},
				{ID: "mystery-img-on", TweetID: "t2", Type: "mystery", URL: "https://pbs.twimg.com/c.bin"},
				{ID: "untyped-blank", TweetID: "t2", Type: "", URL: ""},
			},
		},
	}
	require.NoError(t, store.DB.Create(&tweets).Error)

	var queued []string
	require.NoError(t, pendingQuery(offlineFolders{}).Order("id").Pluck("id", &queued).Error)
	assert.Equal(t, []string{"mystery-img-on", "photo-on", "photo-still-on", "video-on"}, queued)

	assert.True(t, ShouldDownloadFor("keeps-video", store.MediaModel{Type: "video"}))
	assert.False(t, ShouldDownloadFor("no-video", store.MediaModel{Type: "video"}))
	assert.True(t, ShouldDownloadFor("no-video", store.MediaModel{Type: "photo"}))
	// The query and the worker agree on every unknown-type row above.
	assert.False(t, ShouldDownloadFor("no-video", store.MediaModel{Type: "mystery", URL: "https://video.twimg.com/c.mp4?tag=1"}))
	assert.True(t, ShouldDownloadFor("no-video", store.MediaModel{Type: "mystery", URL: "https://pbs.twimg.com/c.bin"}))
	assert.False(t, ShouldDownloadFor("no-video", store.MediaModel{Type: "", URL: ""}))
}

// A media folder on a NAS that is not connected must leave its files pending
// — not spend their retries and mark them given up — and must not hold up an
// account whose folder is fine. Once the folder is back, they download.
func TestProcessQueueWaitsForOfflineMediaFolder(t *testing.T) {
	originalDB := store.DB
	t.Cleanup(func() { store.DB = originalDB })
	t.Cleanup(config.SwapForTest(config.Config{
		MediaDir:       t.TempDir(),
		DownloadVideos: true,
		DownloadImages: true,
	}))
	// Downloads run concurrently, and each new connection to ":memory:"
	// would open an empty database of its own.
	require.NoError(t, store.Init(filepath.Join(t.TempDir(), "bookmarks.db")))

	files := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("image bytes"))
	}))
	t.Cleanup(files.Close)

	local := t.TempDir()
	nas := filepath.Join(t.TempDir(), "NAS", "X media")
	require.NoError(t, store.DB.Create(&[]store.AccountModel{
		{ID: "nas", Handle: "nas", MediaDir: nas, DownloadVideos: true, DownloadImages: true},
		{ID: "local", Handle: "local", MediaDir: local, DownloadVideos: true, DownloadImages: true},
	}).Error)

	// More than one batch of NAS files, queued ahead of the local one.
	var nasMedia []string
	for i := range 6 {
		id := fmt.Sprintf("nas-%d", i)
		nasMedia = append(nasMedia, id)
		require.NoError(t, store.DB.Create(&store.TweetModel{
			ID: "t-" + id, ScreenName: "alice", AccountID: "nas", CreatedAt: time.Now(),
			Media: []store.MediaModel{{ID: id, Type: "photo", URL: files.URL + "/" + id + ".jpg"}},
		}).Error)
	}
	require.NoError(t, store.DB.Create(&store.TweetModel{
		ID: "t-local", ScreenName: "bob", AccountID: "local", CreatedAt: time.Now(),
		Media: []store.MediaModel{{ID: "local-1", Type: "photo", URL: files.URL + "/local.jpg"}},
	}).Error)
	require.NoError(t, accounts.Load())

	ProcessQueue()

	var localMedia store.MediaModel
	require.NoError(t, store.DB.First(&localMedia, "id = ?", "local-1").Error)
	assert.True(t, localMedia.Downloaded, "an offline NAS must not starve another account")

	var waiting []store.MediaModel
	require.NoError(t, store.DB.Where("id IN ?", nasMedia).Find(&waiting).Error)
	require.Len(t, waiting, 6)
	for _, m := range waiting {
		assert.False(t, m.Downloaded, m.ID)
		assert.False(t, m.Failed, m.ID)
		assert.Zero(t, m.RetryCount, "%s: an absent folder is not the file's fault", m.ID)
	}
	assert.NoDirExists(t, filepath.Dir(nas), "the path to the share is not rebuilt locally")

	status, err := Status()
	require.NoError(t, err)
	assert.Equal(t, []string{nas}, status.Offline)
	assert.EqualValues(t, 6, status.Pending)
	assert.EqualValues(t, 6, status.Blocked)

	// The share is mounted again.
	require.NoError(t, os.MkdirAll(nas, 0o755))
	ProcessQueue()
	var downloaded int64
	require.NoError(t, store.DB.Model(&store.MediaModel{}).
		Where("id IN ? AND downloaded = ?", nasMedia, true).Count(&downloaded).Error)
	assert.EqualValues(t, 5, downloaded, "one batch lands as soon as the folder is back")

	status, err = Status()
	require.NoError(t, err)
	assert.Empty(t, status.Offline)
	assert.Zero(t, status.Blocked)
}

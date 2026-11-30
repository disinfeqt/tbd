package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"twitter-bookmarks-downloader/internal/accounts"
	"twitter-bookmarks-downloader/internal/config"
	"twitter-bookmarks-downloader/internal/store"
)

func TestHandleSettingsGetAndPost(t *testing.T) {
	t.Cleanup(config.SwapForTest(config.Config{
		MediaDir:       "media",
		DownloadVideos: true,
		DownloadImages: true,
	}))

	// An empty archive has no accounts, so settings fall through to the global
	// config this test is about.
	originalDB := store.DB
	t.Cleanup(func() { store.DB = originalDB })
	require.NoError(t, store.Init(":memory:"))
	require.NoError(t, accounts.Load())

	originalCwd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(t.TempDir()))
	t.Cleanup(func() {
		require.NoError(t, os.Chdir(originalCwd))
	})

	getRecorder := httptest.NewRecorder()
	handleSettings(getRecorder, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	require.Equal(t, http.StatusOK, getRecorder.Code)
	assert.Contains(t, getRecorder.Body.String(), `"download_images":true`)

	postRecorder := httptest.NewRecorder()
	body := strings.NewReader(`{"download_images":false}`)
	req := httptest.NewRequest(http.MethodPost, "/api/settings", body)
	req.Header.Set("Content-Type", "application/json")
	handleSettings(postRecorder, req)
	require.Equal(t, http.StatusOK, postRecorder.Code)
	assert.Contains(t, postRecorder.Body.String(), `"download_images":false`)
	assert.False(t, config.Current().DownloadImages)

	_, err = os.Stat(config.DefaultPath)
	require.NoError(t, err)
}

// Saving a media folder that no file could reach — an unmounted NAS, a typo —
// must say so instead of "Saved", and must leave the old setting in place.
func TestSettingsRefuseUnreachableMediaFolder(t *testing.T) {
	seedExploreDB(t)
	t.Chdir(t.TempDir()) // the defaults are written to config.json here
	t.Cleanup(config.SwapForTest(config.Config{
		MediaDir: t.TempDir(), DownloadVideos: true, DownloadImages: true,
	}))
	account := accounts.Default()
	before := accounts.MediaDir(account)

	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handleExploreAccounts(rec, httptest.NewRequest(http.MethodPost, "/api/explore/accounts", strings.NewReader(body)))
		return rec
	}
	quote := func(s string) string { return strconv.Quote(s) }

	volume := filepath.Join(t.TempDir(), "NAS")
	unmounted := filepath.Join(volume, "X media")
	for _, id := range []string{account, ""} {
		rec := post(`{"id":` + quote(id) + `,"media_dir":` + quote(unmounted) + `}`)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "account %q", id)
		assert.Contains(t, rec.Body.String(), volume+" does not exist")
	}
	assert.Equal(t, before, accounts.MediaDir(account))
	assert.NotEqual(t, unmounted, config.Current().MediaDir)
	assert.NoDirExists(t, volume)

	// A new folder somewhere real is made on the spot, so it is ready.
	fresh := filepath.Join(t.TempDir(), "TBD")
	rec := post(`{"id":` + quote(account) + `,"media_dir":` + quote(fresh) + `}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, fresh, accounts.MediaDir(account))
	assert.DirExists(t, fresh)

	// Toggling downloads never depends on the folder.
	rec = post(`{"id":` + quote(account) + `,"media_dir":null,"download_images":false}`)
	assert.Equal(t, http.StatusOK, rec.Code)
}

// The userscript calls a sync a success only when the files can follow the
// bookmarks; with the folder unplugged it has to hear about it.
func TestSyncReportsOfflineMediaFolder(t *testing.T) {
	originalDB := store.DB
	t.Cleanup(func() { store.DB = originalDB })
	require.NoError(t, store.Init(":memory:"))
	require.NoError(t, accounts.Load())
	unmounted := filepath.Join(t.TempDir(), "NAS", "X media")
	t.Cleanup(config.SwapForTest(config.Config{
		MediaDir: unmounted, DownloadVideos: true, DownloadImages: true,
	}))

	call := func(handler http.HandlerFunc, method, path, body string) map[string]any {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-TBD-Version", "test")
		req.Header.Set("X-TBD-Account", "42")
		req.Header.Set("X-TBD-Handle", "alice")
		rec := httptest.NewRecorder()
		handler(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var payload map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
		return payload
	}

	synced := call(handleSyncRaw, http.MethodPost, "/api/sync-raw", `{}`)
	assert.Equal(t, true, synced["success"])
	assert.Equal(t, true, synced["media_dir_offline"])
	settings := call(handleSettings, http.MethodGet, "/api/settings", "")
	assert.Equal(t, true, settings["media_dir_offline"])

	// An account that downloads nothing has no use for its folder.
	_, err := accounts.Update("42", nil, ptr(false), ptr(false))
	require.NoError(t, err)
	settings = call(handleSettings, http.MethodGet, "/api/settings", "")
	assert.Equal(t, false, settings["media_dir_offline"])

	// Plugged back in.
	_, err = accounts.Update("42", nil, ptr(true), ptr(true))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(unmounted, 0o755))
	synced = call(handleSyncRaw, http.MethodPost, "/api/sync-raw", `{}`)
	assert.Nil(t, synced["media_dir_offline"])
}

func ptr[T any](v T) *T { return &v }

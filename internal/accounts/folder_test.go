package accounts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A media folder is only ever created where that cannot misplace the
// archive: never by rebuilding the path to a NAS that is not mounted.
func TestEnsureMediaDirCreatesOnlyWhatIsSafe(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, CheckMediaDir(root), "an existing folder is fine as it is")

	fresh := filepath.Join(root, "TBD")
	require.NoError(t, CheckMediaDir(fresh), "a new folder beside existing ones can be made")
	assert.NoDirExists(t, fresh, "checking changes nothing on disk")
	require.NoError(t, EnsureMediaDir(fresh))
	assert.DirExists(t, fresh)

	// The shape of an unmounted share: the volume itself is missing.
	volume := filepath.Join(root, "Volumes", "NAS")
	unmounted := filepath.Join(volume, "Movies", "X media")
	assert.ErrorIs(t, CheckMediaDir(unmounted), ErrMediaDirOffline)
	err := EnsureMediaDir(unmounted)
	require.ErrorIs(t, err, ErrMediaDirOffline)
	assert.Equal(t, filepath.Join(volume, "Movies")+" does not exist", OfflineReason(err))
	assert.NoDirExists(t, filepath.Join(root, "Volumes"), "nothing is rebuilt on the local disk")

	file := filepath.Join(root, "not-a-folder")
	require.NoError(t, os.WriteFile(file, nil, 0o644))
	assert.ErrorIs(t, EnsureMediaDir(file), ErrMediaDirOffline)

	// A relative folder lives inside TBD's own directory, so any depth of it
	// can be made — that is how the default "media" folder starts out.
	t.Chdir(t.TempDir())
	nested := filepath.Join("media", "alice")
	require.NoError(t, EnsureMediaDir(nested))
	assert.DirExists(t, nested)
}

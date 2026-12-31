package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"

	"github.com/umputun/feed-master/app/youtube/feed"
)

func TestStore_SaveAndLoad(t *testing.T) {
	tmpfile := filepath.Join(t.TempDir(), "test.db")
	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	require.NoError(t, err)

	s := BoltDB{DB: db}

	entry := feed.Entry{
		ChannelID: "chan1",
		VideoID:   "vid1",
		Title:     "title1",
		Published: time.Date(2022, time.March, 21, 16, 45, 22, 0, time.UTC),
	}

	created, err := s.Save(entry)
	require.NoError(t, err)
	assert.True(t, created)

	created, err = s.Save(entry)
	require.NoError(t, err)
	assert.False(t, created)

	res, err := s.Load("chan1", 100)
	require.NoError(t, err)
	assert.Len(t, res, 1)
	assert.Equal(t, "vid1", res[0].VideoID)

	entry2 := feed.Entry{
		ChannelID: "chan1",
		VideoID:   "vid2",
		Title:     "title2",
		Published: time.Date(2022, time.March, 21, 17, 45, 22, 0, time.UTC),
	}
	created, err = s.Save(entry2)
	require.NoError(t, err)
	assert.True(t, created)

	res, err = s.Load("chan1", 100)
	require.NoError(t, err)
	assert.Len(t, res, 2)
	assert.Equal(t, "vid2", res[0].VideoID)

	res, err = s.Load("chan1", 1)
	require.NoError(t, err)
	assert.Len(t, res, 1)
	assert.Equal(t, "vid2", res[0].VideoID)
}

func TestStore_Remove(t *testing.T) {
	ts := time.Date(2022, time.March, 21, 16, 45, 22, 0, time.UTC)
	entries := []feed.Entry{
		{ChannelID: "chan1", VideoID: "vid1", File: "f1.mp3", Published: ts},
		{ChannelID: "chan1", VideoID: "vid2", File: "f2.mp3", Published: ts.Add(time.Hour)},
		{ChannelID: "chan1", VideoID: "dup", File: "dup.mp3", Published: ts.Add(2 * time.Hour)},
		{ChannelID: "chan1", VideoID: "nofile", Published: ts.Add(3 * time.Hour)},
		{ChannelID: "chan1", VideoID: "dup", File: "dup.mp3", Published: ts.Add(4 * time.Hour)},
		{ChannelID: "chan1", VideoID: "vid3", File: "f3.mp3", Published: ts.Add(5 * time.Hour)},
		{ChannelID: "chan2", VideoID: "vid1", File: "other.mp3", Published: ts},
	}

	tests := []struct {
		name    string
		channel string
		video   string
		files   []string
		left    []string
	}{
		{"newest", "chan1", "vid3", []string{"f3.mp3"}, []string{"dup", "nofile", "dup", "vid2", "vid1"}},
		{"middle", "chan1", "vid2", []string{"f2.mp3"}, []string{"vid3", "dup", "nofile", "dup", "vid1"}},
		{"oldest", "chan1", "vid1", []string{"f1.mp3"}, []string{"vid3", "dup", "nofile", "dup", "vid2"}},
		{"several records", "chan1", "dup", []string{"dup.mp3", "dup.mp3"}, []string{"vid3", "nofile", "vid2", "vid1"}},
		{"empty file", "chan1", "nofile", []string{""}, []string{"vid3", "dup", "dup", "vid2", "vid1"}},
		{"unknown video", "chan1", "nope", nil, []string{"vid3", "dup", "nofile", "dup", "vid2", "vid1"}},
		{"unknown channel", "chan3", "vid1", nil, []string{"vid3", "dup", "nofile", "dup", "vid2", "vid1"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := bolt.Open(filepath.Join(t.TempDir(), "test.db"), 0o600, &bolt.Options{Timeout: 1 * time.Second})
			require.NoError(t, err)
			defer db.Close()
			s := BoltDB{DB: db}
			for _, e := range entries {
				created, saveErr := s.Save(e)
				require.NoError(t, saveErr)
				require.True(t, created)
			}

			files, err := s.Remove(feed.Entry{ChannelID: tt.channel, VideoID: tt.video})
			require.NoError(t, err)
			assert.Equal(t, tt.files, files)

			res, err := s.Load("chan1", 100)
			require.NoError(t, err)
			left := make([]string, 0, len(res))
			for _, e := range res {
				left = append(left, e.VideoID)
			}
			assert.Equal(t, tt.left, left)

			res, err = s.Load("chan2", 100)
			require.NoError(t, err)
			assert.Len(t, res, 1)
		})
	}

	t.Run("closed db", func(t *testing.T) {
		db, err := bolt.Open(filepath.Join(t.TempDir(), "test.db"), 0o600, &bolt.Options{Timeout: 1 * time.Second})
		require.NoError(t, err)
		require.NoError(t, db.Close())
		s := BoltDB{DB: db}
		files, err := s.Remove(feed.Entry{ChannelID: "chan1", VideoID: "vid1"})
		require.ErrorContains(t, err, "update store")
		assert.Empty(t, files)
	})
}

func TestStore_Exist(t *testing.T) {
	tmpfile := filepath.Join(t.TempDir(), "test.db")
	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)

	s := BoltDB{DB: db}

	entry := feed.Entry{
		ChannelID: "chan1",
		VideoID:   "vid1",
		Title:     "title1",
		Published: time.Date(2022, time.March, 21, 16, 45, 22, 0, time.UTC),
	}

	created, err := s.Save(entry)
	require.NoError(t, err)
	assert.True(t, created)

	ok, err := s.Exist(entry)
	require.NoError(t, err)
	assert.True(t, ok)

	ok, err = s.Exist(feed.Entry{ChannelID: "chan2", VideoID: "vid2"})
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestBoldDB_RemoveOld(t *testing.T) {
	tmpfile := filepath.Join(t.TempDir(), "test.db")
	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)

	s := BoltDB{DB: db}
	{
		entry := feed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid1",
			Title:     "title1",
			Published: time.Date(2022, time.March, 21, 16, 45, 22, 0, time.UTC),
			File:      "f1",
		}
		created, e := s.Save(entry)
		require.NoError(t, e)
		assert.True(t, created)
	}
	{
		entry := feed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid2",
			Title:     "title2",
			Published: time.Date(2022, time.March, 21, 17, 45, 22, 0, time.UTC),
			File:      "f2",
		}
		created, e := s.Save(entry)
		require.NoError(t, e)
		assert.True(t, created)
	}
	{
		entry := feed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid3",
			Title:     "title3",
			Published: time.Date(2022, time.March, 21, 18, 45, 22, 0, time.UTC),
			File:      "f3",
		}
		created, e := s.Save(entry)
		require.NoError(t, e)
		assert.True(t, created)
	}

	res, err := s.RemoveOld("chan1", 1)
	require.NoError(t, err)
	assert.Equal(t, []string{"f2", "f1"}, res)
}

func TestBoltDB_RemoveOldFailedCommit(t *testing.T) {
	// regression: files of entries kept by a failed commit were returned for deletion
	dbFile := filepath.Join(t.TempDir(), "test.db")
	db, err := bolt.Open(dbFile, 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	s := BoltDB{DB: db}
	ts := time.Date(2022, time.March, 21, 16, 45, 22, 0, time.UTC)
	for i, id := range []string{"vid1", "vid2", "vid3"} {
		_, err = s.Save(feed.Entry{ChannelID: "chan1", VideoID: id, File: id + ".mp3", Published: ts.Add(time.Duration(i) * time.Hour)})
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())

	readOnlyFile := func(name string, _ int, perm os.FileMode) (*os.File, error) {
		return os.OpenFile(name, os.O_RDONLY, perm) //nolint:gosec // test file path is safe
	}
	db, err = bolt.Open(dbFile, 0o600, &bolt.Options{Timeout: 1 * time.Second, OpenFile: readOnlyFile})
	require.NoError(t, err)
	defer db.Close()
	s = BoltDB{DB: db}

	files, err := s.RemoveOld("chan1", 1)
	require.ErrorContains(t, err, "update store")
	assert.Empty(t, files)

	res, err := s.Load("chan1", 10)
	require.NoError(t, err)
	assert.Len(t, res, 3)
}

func TestBoltDB_SetProcessed(t *testing.T) {
	tmpfile := filepath.Join(t.TempDir(), "test.db")
	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)

	s := BoltDB{DB: db}

	{
		entry := feed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid1",
			Title:     "title1",
			Published: time.Date(2022, time.March, 21, 16, 45, 22, 0, time.UTC),
			File:      "f1",
		}
		e := s.SetProcessed(entry)
		require.NoError(t, e)
	}
	{
		entry := feed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid2",
			Title:     "title2",
			Published: time.Date(2022, time.March, 21, 17, 45, 22, 0, time.UTC),
			File:      "f2",
		}
		e := s.SetProcessed(entry)
		require.NoError(t, e)
	}
	{
		entry := feed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid3",
			Title:     "title3",
			Published: time.Date(2022, time.March, 21, 18, 45, 22, 0, time.UTC),
			File:      "f3",
		}
		e := s.SetProcessed(entry)
		require.NoError(t, e)
	}

	count := s.CountProcessed()
	assert.Equal(t, 3, count)

	found, ts, err := s.CheckProcessed(feed.Entry{ChannelID: "chan1", VideoID: "vid2"})
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, time.Date(2022, time.March, 21, 17, 45, 22, 0, time.UTC), ts)

	found, ts, err = s.CheckProcessed(feed.Entry{ChannelID: "chan1", VideoID: "vid3"})
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, time.Date(2022, time.March, 21, 18, 45, 22, 0, time.UTC), ts)

	found, _, err = s.CheckProcessed(feed.Entry{ChannelID: "chan1", VideoID: "vidXXX"})
	require.NoError(t, err)
	assert.False(t, found)

	err = s.ResetProcessed(feed.Entry{ChannelID: "chan1", VideoID: "vid2"})
	require.NoError(t, err)
	found, _, err = s.CheckProcessed(feed.Entry{ChannelID: "chan1", VideoID: "vid2"})
	require.NoError(t, err)
	assert.False(t, found)
}

func TestBoltDB_FirstSeen(t *testing.T) {
	tmpfile := filepath.Join(t.TempDir(), "test.db")
	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	s := BoltDB{DB: db}

	entry := feed.Entry{ChannelID: "chan1", VideoID: "vid1", Published: time.Date(2026, time.October, 27, 19, 11, 44, 0, time.UTC)}
	first := time.Date(2026, time.October, 27, 19, 17, 36, 123, time.UTC)

	found, _, err := s.CheckFirstSeen(entry)
	require.NoError(t, err)
	assert.False(t, found)

	require.NoError(t, s.SetFirstSeen(entry, first))
	require.NoError(t, s.SetFirstSeen(entry, first.Add(26*time.Hour)))

	found, ts, err := s.CheckFirstSeen(entry)
	require.NoError(t, err)
	assert.True(t, found)
	assert.True(t, ts.Equal(first), "first sighting kept, got %v", ts)

	found, _, err = s.CheckFirstSeen(feed.Entry{ChannelID: "chan1", VideoID: "vid2"})
	require.NoError(t, err)
	assert.False(t, found)

	require.NoError(t, s.SetProcessed(entry))
	found, _, err = s.CheckFirstSeen(entry)
	require.NoError(t, err)
	assert.False(t, found, "processed entry drops first sighting")
}

func TestBoltDB_Last(t *testing.T) {
	tmpfile := filepath.Join(t.TempDir(), "test.db")
	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)

	s := BoltDB{DB: db, Channels: []string{"chan1", "chan2"}}
	_, err = s.Last()
	require.EqualError(t, err, "can't load last entry for chan1: view store: no bucket for chan1")

	{
		entry := feed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid1",
			Title:     "title1",
			Published: time.Date(2022, time.March, 21, 16, 45, 22, 0, time.UTC),
			File:      "f1",
		}
		created, e := s.Save(entry)
		require.NoError(t, e)
		assert.True(t, created)
	}
	{
		entry := feed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid2",
			Title:     "title2",
			Published: time.Date(2022, time.March, 21, 17, 45, 22, 0, time.UTC),
			File:      "f2",
		}
		created, e := s.Save(entry)
		require.NoError(t, e)
		assert.True(t, created)
	}
	{
		entry := feed.Entry{
			ChannelID: "chan2",
			VideoID:   "vid3",
			Title:     "title3",
			Published: time.Date(2022, time.March, 21, 17, 46, 22, 0, time.UTC),
			File:      "f3",
		}
		created, e := s.Save(entry)
		require.NoError(t, e)
		assert.True(t, created)
	}

	res, err := s.Last()
	require.NoError(t, err)
	assert.Equal(t, "vid3", res.VideoID)
}

package proc

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/umputun/feed-master/app/feed"
)

const pubDate = "Mon, 02 Jan 2006 15:04:05 -0700"

func TestSaveIfInvalidPubDate(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())

	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	bdb := &BoltDB{DB: db}

	item := feed.Item{
		PubDate: "100500",
	}
	created, err := bdb.Save("radio-t", item, 100)
	assert.False(t, created)
	assert.EqualError(t, err, "parse pubdate 100500: parsing time \"100500\" as \"Mon, 02 Jan 2006 15:04:05 -0700\": cannot parse \"100500\" as \"Mon\"")
}

func TestSave(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())
	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	bdb := &BoltDB{DB: db}

	item := feed.Item{
		PubDate: pubDate,
	}

	created, err := bdb.Save("radio-t", item, 100)

	assert.True(t, created)
	assert.NoError(t, err)
}

func TestSaveIfItemIsExists(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())
	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	bdb := &BoltDB{DB: db}

	item := feed.Item{
		PubDate: pubDate,
	}
	_, err = bdb.Save("radio-t", item, 100)
	require.NoError(t, err)

	created, err := bdb.Save("radio-t", item, 100)

	assert.False(t, created)
	assert.NoError(t, err)
}

func TestSaveSameGUIDNewPubDate(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "store.db"), 0o600, &bolt.Options{Timeout: time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	bdb := &BoltDB{DB: db}

	created, err := bdb.Save("radio-t", feed.Item{GUID: "guid-1", Title: "first", PubDate: pubDate}, 100)
	require.NoError(t, err)
	require.True(t, created)

	created, err = bdb.Save("radio-t", feed.Item{GUID: "guid-1", Title: "edited", PubDate: "Mon, 02 Jan 2006 16:04:05 -0700"}, 100)
	require.NoError(t, err)
	assert.False(t, created)

	items, err := bdb.Load("radio-t", 10, false)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "first", items[0].Title)
	assert.Equal(t, pubDate, items[0].PubDate)
}

func TestSaveEmptyGUIDNewPubDate(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "store.db"), 0o600, &bolt.Options{Timeout: time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	bdb := &BoltDB{DB: db}

	created, err := bdb.Save("radio-t", feed.Item{Title: "first", PubDate: pubDate}, 100)
	require.NoError(t, err)
	require.True(t, created)

	created, err = bdb.Save("radio-t", feed.Item{Title: "second", PubDate: "Mon, 02 Jan 2006 16:04:05 -0700"}, 100)
	require.NoError(t, err)
	assert.True(t, created)

	items, err := bdb.Load("radio-t", 10, false)
	require.NoError(t, err)
	assert.Len(t, items, 2)
}

func TestSaveOlderThanKept(t *testing.T) {
	base := time.Date(2026, 1, 2, 15, 0, 0, 0, time.UTC)
	kept := []feed.Item{
		{GUID: "kept-1", PubDate: base.Format(time.RFC1123Z)},
		{GUID: "kept-2", PubDate: base.Add(time.Hour).Format(time.RFC1123Z)},
	}

	tbl := []struct {
		name    string
		pubDate time.Time
		keep    int
		created bool
	}{
		{"older, feed is full", base.Add(-time.Hour), 2, false},
		{"older, feed is over the limit", base.Add(-time.Hour), 1, false},
		{"older, feed has room", base.Add(-time.Hour), 3, true},
		{"between the kept ones, feed is full", base.Add(time.Minute), 2, true},
		{"between the kept ones, feed is over the limit", base.Add(time.Minute), 1, false},
		{"newest, feed is full", base.Add(2 * time.Hour), 2, true},
	}

	for _, tt := range tbl {
		t.Run(tt.name, func(t *testing.T) {
			db, err := bolt.Open(filepath.Join(t.TempDir(), "test.bdb"), 0o600, &bolt.Options{Timeout: time.Second})
			require.NoError(t, err)
			defer db.Close()
			bdb := &BoltDB{DB: db}
			for _, item := range kept {
				_, err = bdb.Save("radio-t", item, 100)
				require.NoError(t, err)
			}

			created, err := bdb.Save("radio-t", feed.Item{GUID: "new", PubDate: tt.pubDate.Format(time.RFC1123Z)}, tt.keep)
			require.NoError(t, err)
			assert.Equal(t, tt.created, created)

			_, err = bdb.removeOld("radio-t", tt.keep)
			require.NoError(t, err)
			items, err := bdb.Load("radio-t", 100, false)
			require.NoError(t, err)
			stored := slices.ContainsFunc(items, func(item feed.Item) bool { return item.GUID == "new" })
			assert.Equal(t, tt.created, stored, "an item reported as created survives the cleanup")
		})
	}
}

func TestSaveSameSecondInFullFeed(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "test.bdb"), 0o600, &bolt.Options{Timeout: time.Second})
	require.NoError(t, err)
	defer db.Close()
	bdb := &BoltDB{DB: db}

	created := map[string]int{}
	for range 3 {
		for _, guid := range []string{"1", "2"} {
			ok, err := bdb.Save("radio-t", feed.Item{GUID: guid, PubDate: pubDate}, 1)
			require.NoError(t, err)
			if ok {
				created[guid]++
			}
			_, err = bdb.removeOld("radio-t", 1)
			require.NoError(t, err)
		}
	}
	require.NotEmpty(t, created)
	for guid, count := range created {
		assert.Equal(t, 1, count, "guid %s", guid)
	}
}

func TestSaveFailedCommit(t *testing.T) {
	// regression: an item rolled back by a failed commit was reported as created and posted
	db, err := bolt.Open(filepath.Join(t.TempDir(), "test.bdb"), 0o600, &bolt.Options{Timeout: time.Second, MaxSize: 1 << 16})
	require.NoError(t, err)
	defer db.Close()
	bdb := &BoltDB{DB: db}

	item := feed.Item{GUID: "1", PubDate: pubDate, Link: strings.Repeat("a", 1<<20)}
	created, err := bdb.Save("radio-t", item, 100)
	require.ErrorIs(t, err, bolterrors.ErrMaxSizeReached)
	assert.False(t, created)

	_, err = bdb.Load("radio-t", 100, false)
	require.EqualError(t, err, "view db: no bucket for radio-t")
}

func TestLoadIfNotBucket(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())
	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	bdb := &BoltDB{DB: db}

	feedItems, err := bdb.Load("100500", 5, false)

	assert.Empty(t, feedItems)
	assert.EqualError(t, err, "view db: no bucket for 100500")
}

func TestLoad(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())
	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	bdb := &BoltDB{DB: db}

	_, err = bdb.Save("radio-t", feed.Item{PubDate: pubDate}, 100)
	require.NoError(t, err)

	items, err := bdb.Load("radio-t", 5, false)

	require.NoError(t, err)
	assert.Len(t, items, 1)
	assert.Equal(t, pubDate, items[0].PubDate)
}

func TestLoadChackMax(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())
	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	bdb := &BoltDB{DB: db}

	_, err = bdb.Save("radio-t", feed.Item{PubDate: pubDate, GUID: "1"}, 100)
	require.NoError(t, err)

	_, err = bdb.Save("radio-t", feed.Item{PubDate: pubDate, GUID: "2"}, 100)
	require.NoError(t, err)

	cases := []struct {
		max   int
		count int
	}{
		{0, 0},
		{1, 1},
		{2, 2},
		{5, 2},
	}

	for i, tc := range cases {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			items, err := bdb.Load("radio-t", tc.max, false)

			require.NoError(t, err)
			assert.Len(t, items, tc.count)
		})
	}
}

func TestRemoveOldIfNotExistsBucket(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())
	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	bdb := &BoltDB{DB: db}

	count, err := bdb.removeOld("radio-t", 5)

	require.EqualError(t, err, "update db: no bucket for radio-t")
	assert.Equal(t, 0, count)
}

func TestRemoveOld(t *testing.T) {
	cases := []struct {
		keep        int
		countDelete int
	}{
		{0, 2},
		{1, 1},
		{2, 0},
	}

	for i, tc := range cases {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			tmpfile, _ := os.CreateTemp("", "")
			defer os.Remove(tmpfile.Name())
			db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
			require.NoError(t, err)
			bdb := &BoltDB{DB: db}
			_, err = bdb.Save("radio-t", feed.Item{PubDate: pubDate, GUID: "1"}, 100)
			require.NoError(t, err)

			_, err = bdb.Save("radio-t", feed.Item{PubDate: pubDate, GUID: "2"}, 100)
			require.NoError(t, err)

			count, err := bdb.removeOld("radio-t", tc.keep)

			require.NoError(t, err)
			assert.Equal(t, tc.countDelete, count)
		})
	}
}

func TestRemoveOldKeepsNewestItems(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())
	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	defer db.Close()
	bdb := &BoltDB{DB: db}

	baseTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 100 {
		itemTime := baseTime.Add(time.Duration(i) * time.Hour)
		item := feed.Item{PubDate: itemTime.Format(time.RFC1123Z), GUID: "item-" + strconv.Itoa(i), Title: "Item " + strconv.Itoa(i)}
		_, err = bdb.Save("test-feed", item, 100)
		require.NoError(t, err)
	}

	count, err := bdb.removeOld("test-feed", 50)
	require.NoError(t, err)
	assert.Equal(t, 50, count)

	items, err := bdb.Load("test-feed", 100, false)
	require.NoError(t, err)
	require.Len(t, items, 50)

	for i, item := range items {
		expectedGUID := "item-" + strconv.Itoa(99-i)
		assert.Equal(t, expectedGUID, item.GUID, "item at position %d should be %s but got %s", i, expectedGUID, item.GUID)
	}
}

func TestRemoveOldRepeatedCycles(t *testing.T) {
	tmpfile, _ := os.CreateTemp("", "")
	defer os.Remove(tmpfile.Name())
	db, err := bolt.Open(tmpfile.Name(), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	defer db.Close()
	bdb := &BoltDB{DB: db}

	baseTime := time.Date(2024, 12, 29, 0, 0, 0, 0, time.UTC)
	item1 := feed.Item{PubDate: baseTime.Format(time.RFC1123Z), GUID: "item-old-1", Title: "Old Item 1"}
	item2 := feed.Item{PubDate: baseTime.Add(1 * time.Hour).Format(time.RFC1123Z), GUID: "item-old-2", Title: "Old Item 2"}

	for cycle := range 5 {
		created1, err := bdb.Save("test-feed", item1, 100)
		require.NoError(t, err)
		created2, err := bdb.Save("test-feed", item2, 100)
		require.NoError(t, err)

		if cycle == 0 {
			assert.True(t, created1, "cycle %d: item1 should be created on first cycle", cycle)
			assert.True(t, created2, "cycle %d: item2 should be created on first cycle", cycle)
		} else {
			assert.False(t, created1, "cycle %d: item1 should NOT be recreated, but created=%v", cycle, created1)
			assert.False(t, created2, "cycle %d: item2 should NOT be recreated, but created=%v", cycle, created2)
		}

		_, err = bdb.removeOld("test-feed", 5)
		require.NoError(t, err)
	}
}

func TestStore_Remove(t *testing.T) {
	t.Run("remove existing item", func(t *testing.T) {
		dbPath := t.TempDir() + "/test.db"
		db, err := bolt.Open(dbPath, 0o600, &bolt.Options{Timeout: 1 * time.Second})
		require.NoError(t, err)
		defer db.Close()
		bdb := &BoltDB{DB: db}

		// save two items
		_, err = bdb.Save("test-feed", feed.Item{PubDate: pubDate, GUID: "guid1", Title: "title1"}, 100)
		require.NoError(t, err)
		_, err = bdb.Save("test-feed", feed.Item{PubDate: pubDate, GUID: "guid2", Title: "title2"}, 100)
		require.NoError(t, err)

		// verify both exist
		items, err := bdb.Load("test-feed", 10, false)
		require.NoError(t, err)
		assert.Len(t, items, 2)

		// remove one item
		removed, err := bdb.Remove("test-feed", "guid1")
		require.NoError(t, err)
		assert.True(t, removed)

		// verify only one remains
		items, err = bdb.Load("test-feed", 10, false)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, "guid2", items[0].GUID)
	})

	t.Run("item not found", func(t *testing.T) {
		dbPath := t.TempDir() + "/test.db"
		db, err := bolt.Open(dbPath, 0o600, &bolt.Options{Timeout: 1 * time.Second})
		require.NoError(t, err)
		defer db.Close()
		bdb := &BoltDB{DB: db}

		// save an item
		_, err = bdb.Save("test-feed", feed.Item{PubDate: pubDate, GUID: "guid1", Title: "title1"}, 100)
		require.NoError(t, err)

		// try to remove non-existent item
		removed, err := bdb.Remove("test-feed", "non-existent")
		require.NoError(t, err)
		assert.False(t, removed)
	})

	t.Run("bucket not found", func(t *testing.T) {
		dbPath := t.TempDir() + "/test.db"
		db, err := bolt.Open(dbPath, 0o600, &bolt.Options{Timeout: 1 * time.Second})
		require.NoError(t, err)
		defer db.Close()
		bdb := &BoltDB{DB: db}

		// try to remove from non-existent bucket
		removed, err := bdb.Remove("non-existent-feed", "guid1")
		require.NoError(t, err)
		assert.False(t, removed)
	})

	t.Run("same guid stored twice", func(t *testing.T) {
		dbPath := t.TempDir() + "/test.db"
		db, err := bolt.Open(dbPath, 0o600, &bolt.Options{Timeout: 1 * time.Second})
		require.NoError(t, err)
		defer db.Close()
		bdb := &BoltDB{DB: db}

		_, err = bdb.Save("test-feed", feed.Item{PubDate: pubDate, GUID: "guid2"}, 100)
		require.NoError(t, err)
		err = db.Update(func(tx *bolt.Tx) error {
			bucket := tx.Bucket([]byte("test-feed"))
			for _, key := range []string{"1-dup", "2-dup"} {
				require.NoError(t, bucket.Put([]byte(key), []byte(`{"GUID":"guid1"}`)))
			}
			return nil
		})
		require.NoError(t, err)
		items, err := bdb.Load("test-feed", 10, false)
		require.NoError(t, err)
		require.Len(t, items, 3)

		removed, err := bdb.Remove("test-feed", "guid1")
		require.NoError(t, err)
		assert.True(t, removed)

		items, err = bdb.Load("test-feed", 10, false)
		require.NoError(t, err)
		require.Len(t, items, 1)
		assert.Equal(t, "guid2", items[0].GUID)
	})

	t.Run("closed db", func(t *testing.T) {
		db, err := bolt.Open(t.TempDir()+"/test.db", 0o600, &bolt.Options{Timeout: 1 * time.Second})
		require.NoError(t, err)
		require.NoError(t, db.Close())
		bdb := &BoltDB{DB: db}
		removed, err := bdb.Remove("test-feed", "guid1")
		require.ErrorContains(t, err, "update db")
		assert.False(t, removed)
	})
}

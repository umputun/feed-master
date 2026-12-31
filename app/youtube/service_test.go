package youtube

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"

	rssfeed "github.com/umputun/feed-master/app/feed"
	ytfeed "github.com/umputun/feed-master/app/youtube/feed"
	"github.com/umputun/feed-master/app/youtube/store"

	"github.com/umputun/feed-master/app/youtube/mocks"
)

func TestService_DoYtDlpUpdateOnStartup(t *testing.T) {
	tempDir := t.TempDir()
	markerFile := filepath.Join(tempDir, "ytdlp-updated")

	chans := &mocks.ChannelServiceMock{
		GetFunc: func(_ context.Context, chanID string, _ ytfeed.Type) ([]ytfeed.Entry, error) {
			return []ytfeed.Entry{}, nil
		},
	}

	tmpfile := filepath.Join(tempDir, "test.db")
	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	boltStore := &store.BoltDB{DB: db}

	t.Run("runs update on startup when enabled", func(t *testing.T) {
		_ = os.Remove(markerFile)
		svc := Service{
			Feeds:           []FeedInfo{{ID: "ch1", Name: "n1", Type: ytfeed.FTChannel}},
			Downloader:      &mocks.DownloaderServiceMock{},
			ChannelService:  chans,
			Store:           boltStore,
			CheckDuration:   time.Millisecond * 500,
			KeepPerChannel:  10,
			RSSFileStore:    RSSFileStore{Enabled: false},
			DurationService: &mocks.DurationServiceMock{FileFunc: func(string) int { return 0 }},
			YtDlpUpdOnStart: true,
			YtDlpUpdCommand: "touch " + markerFile,
		}

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = svc.Do(ctx) }()
		t.Cleanup(func() { cancel(); <-done })

		require.Eventually(t, func() bool { _, e := os.Stat(markerFile); return e == nil },
			time.Second*5, time.Millisecond*10, "yt-dlp update command should run on startup")
		cancel()
		<-done
	})

	t.Run("skips update on startup when disabled", func(t *testing.T) {
		_ = os.Remove(markerFile)
		svc := Service{
			Feeds:           []FeedInfo{{ID: "ch1", Name: "n1", Type: ytfeed.FTChannel}},
			Downloader:      &mocks.DownloaderServiceMock{},
			ChannelService:  chans,
			Store:           boltStore,
			CheckDuration:   time.Millisecond * 500,
			KeepPerChannel:  10,
			RSSFileStore:    RSSFileStore{Enabled: false},
			DurationService: &mocks.DurationServiceMock{FileFunc: func(string) int { return 0 }},
			YtDlpUpdOnStart: false,
			YtDlpUpdCommand: "touch " + markerFile,
		}

		before := len(chans.GetCalls())
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = svc.Do(ctx) }()
		t.Cleanup(func() { cancel(); <-done })

		require.Eventually(t, func() bool { return len(chans.GetCalls()) > before },
			time.Second*5, time.Millisecond*10, "startup update decision happens before the first channel poll")
		cancel()
		<-done

		assert.NoFileExists(t, markerFile, "yt-dlp update command should not run when force_on_startup is false")
	})
}

func TestService_Do(t *testing.T) {
	run := func(t *testing.T, checkDuration time.Duration, wantPolls int32) {
		var polls atomic.Int32
		chans := &mocks.ChannelServiceMock{
			GetFunc: func(_ context.Context, _ string, _ ytfeed.Type) ([]ytfeed.Entry, error) {
				polls.Add(1)
				return nil, nil
			},
		}

		tempDir := t.TempDir()
		db, err := bolt.Open(filepath.Join(tempDir, "test.db"), 0o600, &bolt.Options{Timeout: 5 * time.Second})
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		svc := Service{
			Feeds:           []FeedInfo{{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel}},
			Downloader:      &mocks.DownloaderServiceMock{},
			ChannelService:  chans,
			Store:           &store.BoltDB{DB: db},
			CheckDuration:   checkDuration,
			KeepPerChannel:  10,
			DurationService: &mocks.DurationServiceMock{FileFunc: func(string) int { return 0 }},
			SkipShorts:      time.Second * 60,
		}

		ctx, cancel := context.WithCancel(context.Background())
		res := make(chan error, 1)
		done := make(chan struct{})
		go func() { defer close(done); res <- svc.Do(ctx) }()
		t.Cleanup(func() { cancel(); <-done })

		require.Eventually(t, func() bool { return polls.Load() >= wantPolls },
			time.Second*5, time.Millisecond*5)
		cancel()
		<-done
		require.ErrorIs(t, <-res, context.Canceled)
	}

	t.Run("processes channels before the first tick", func(t *testing.T) { run(t, time.Hour, 1) })
	t.Run("polls again on each tick", func(t *testing.T) { run(t, time.Millisecond*10, 3) })
}

func TestService_DoFailedSave(t *testing.T) {
	// regression: one failed save ended the service, and no channel was checked until a restart
	db, err := bolt.Open(filepath.Join(t.TempDir(), "test.db"), 0o600, &bolt.Options{Timeout: 5 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	boltStore := &store.BoltDB{DB: db}

	var saves atomic.Int32
	storeSvc := &mocks.StoreServiceMock{
		SaveFunc: func(entry ytfeed.Entry) (bool, error) {
			if saves.Add(1) <= 2 {
				return false, errors.New("no space left on device")
			}
			return boltStore.Save(entry)
		},
		LoadFunc:           boltStore.Load,
		ExistFunc:          boltStore.Exist,
		RemoveOldFunc:      boltStore.RemoveOld,
		SetProcessedFunc:   boltStore.SetProcessed,
		CheckProcessedFunc: boltStore.CheckProcessed,
		CountProcessedFunc: boltStore.CountProcessed,
		SetFirstSeenFunc:   boltStore.SetFirstSeen,
		CheckFirstSeenFunc: boltStore.CheckFirstSeen,
	}
	svc := Service{
		Feeds: []FeedInfo{{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel}},
		Downloader: &mocks.DownloaderServiceMock{
			GetFunc: func(_ context.Context, _ string, fname string) (string, error) { return fname, nil },
		},
		ChannelService: &mocks.ChannelServiceMock{
			GetFunc: func(_ context.Context, chanID string, _ ytfeed.Type) ([]ytfeed.Entry, error) {
				return []ytfeed.Entry{{ChannelID: chanID, VideoID: "vid1", Title: "title1", Published: time.Now()}}, nil
			},
		},
		Store:           storeSvc,
		CheckDuration:   time.Millisecond * 10,
		KeepPerChannel:  10,
		DurationService: &mocks.DurationServiceMock{FileFunc: func(string) int { return 0 }},
	}

	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan error, 1)
	done := make(chan struct{})
	go func() { defer close(done); res <- svc.Do(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	require.Eventually(t, func() bool {
		entries, loadErr := boltStore.Load("channel1", 10)
		return loadErr == nil && len(entries) == 1
	}, time.Second*5, time.Millisecond*5, "entry should be saved once the store works again")
	cancel()
	<-done
	require.ErrorIs(t, <-res, context.Canceled)
}

func TestService_procChannels(t *testing.T) {
	tempDir := t.TempDir()
	shortVideo := filepath.Join(tempDir, "122b672d10e77708b51c041f852615dc0eedf354.mp3")
	chans := &mocks.ChannelServiceMock{
		GetFunc: func(_ context.Context, chanID string, _ ytfeed.Type) ([]ytfeed.Entry, error) {
			return []ytfeed.Entry{
				{ChannelID: chanID, VideoID: "vid1", Title: "title1", Published: time.Now()},
				{ChannelID: chanID, VideoID: "vid2", Title: "title2", Published: time.Now()},
				{ChannelID: chanID, VideoID: "vid2", Title: "title2", Published: time.Now()},               // duplicate
				{ChannelID: chanID, VideoID: "vid3", Title: "title3", Published: time.Now(), Duration: 40}, // short
			}, nil
		},
	}
	downloader := &mocks.DownloaderServiceMock{
		GetFunc: func(_ context.Context, _ string, fname string) (string, error) {
			fpath := filepath.Join(tempDir, fname+".mp3")
			_, err := os.Create(fpath) //nolint:gosec // test file path is safe
			require.NoError(t, err)
			return fpath, nil
		},
	}

	duration := &mocks.DurationServiceMock{
		FileFunc: func(fname string) int {
			if fname == shortVideo {
				return 30
			}
			return 1234
		},
	}

	tmpfile := filepath.Join(tempDir, "test.db")
	defer os.Remove(tmpfile)

	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	boltStore := &store.BoltDB{DB: db}
	svc := Service{
		Feeds: []FeedInfo{
			{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel},
			{ID: "channel2", Name: "name2", Type: ytfeed.FTPlaylist},
		},
		Downloader:      downloader,
		ChannelService:  chans,
		Store:           boltStore,
		KeepPerChannel:  10,
		RSSFileStore:    RSSFileStore{Enabled: true, Location: tempDir},
		DurationService: duration,
		SkipShorts:      time.Second * 60,
	}

	require.NoError(t, svc.procChannels(context.Background()))
	require.NoError(t, svc.procChannels(context.Background()))

	require.Len(t, chans.GetCalls(), 4)
	assert.Equal(t, "channel1", chans.GetCalls()[0].ChanID)
	assert.Equal(t, ytfeed.FTChannel, chans.GetCalls()[0].FeedType)
	assert.Equal(t, "channel2", chans.GetCalls()[1].ChanID)
	assert.Equal(t, ytfeed.FTPlaylist, chans.GetCalls()[1].FeedType)
	assert.Equal(t, "channel1", chans.GetCalls()[2].ChanID)
	assert.Equal(t, "channel2", chans.GetCalls()[3].ChanID)

	res, err := boltStore.Load("channel1", 10)
	require.NoError(t, err)
	assert.Len(t, res, 2, "two entries for channel1, skipped duplicate")
	assert.Equal(t, "vid2", res[0].VideoID)
	assert.Equal(t, "vid1", res[1].VideoID)

	res, err = boltStore.Load("channel2", 10)
	require.NoError(t, err)
	assert.Len(t, res, 3, "three entries for channel2, skipped duplicate")
	assert.Equal(t, "vid3", res[0].VideoID)
	assert.Equal(t, "vid2", res[1].VideoID)
	assert.Equal(t, "vid1", res[2].VideoID)

	require.Len(t, downloader.GetCalls(), 6)
	require.Equal(t, "vid1", downloader.GetCalls()[0].ID)
	require.NotEmpty(t, downloader.GetCalls()[0].Fname)

	rssData, err := os.ReadFile(tempDir + "/channel1.xml") //nolint:gosec // test file path
	require.NoError(t, err)
	t.Logf("%s", string(rssData))
	assert.Contains(t, string(rssData), "<guid>channel1::vid1</guid>")
	assert.Contains(t, string(rssData), "<guid>channel1::vid2</guid>")
	assert.Contains(t, string(rssData), "<itunes:duration>1234</itunes:duration>")

	rssData, err = os.ReadFile(tempDir + "/channel2.xml") //nolint:gosec // test file path
	require.NoError(t, err)
	assert.Contains(t, string(rssData), "<guid>channel2::vid1</guid>")
	assert.Contains(t, string(rssData), "<guid>channel2::vid2</guid>")
	assert.Contains(t, string(rssData), "<itunes:duration>1234</itunes:duration>")

	t.Logf("%v", duration.FileCalls())
	// durationService.File called 11 times: 5 in Service.update(), 6 in Service.isShort()
	require.Len(t, duration.FileCalls(), 11)
	assert.Equal(t, filepath.Join(tempDir, "e4650bb3d770eed60faad7ffbed5f33ffb1b89fa.mp3"), duration.FileCalls()[0].Fname)
	assert.Equal(t, filepath.Join(tempDir, "4308c33c7ddb107c2d0c13a905e4c6962001bab4.mp3"), duration.FileCalls()[2].Fname)
	assert.Equal(t, filepath.Join(tempDir, "122b672d10e77708b51c041f852615dc0eedf354.mp3"), duration.FileCalls()[4].Fname)
	assert.Equal(t, filepath.Join(tempDir, "3be877c750abb87daee80c005fe87e7a3f824fed.mp3"), duration.FileCalls()[6].Fname)
	assert.Equal(t, filepath.Join(tempDir, "648f79b3a05ececb8a37600aa0aee332f0374e01.mp3"), duration.FileCalls()[8].Fname)
	assert.NoFileExists(t, shortVideo, "short video should be removed")
	assert.FileExists(t, filepath.Join(tempDir, "e4650bb3d770eed60faad7ffbed5f33ffb1b89fa.mp3"), "non short video should exist")
}

func TestService_procChannelsDelayedDownload(t *testing.T) {
	tempDir := t.TempDir()
	published := time.Now().Add(-26 * time.Hour)
	upcoming := ytfeed.Entry{ChannelID: "channel1", VideoID: "vid1", Title: "upcoming stream", Published: time.Now()}
	finished := ytfeed.Entry{ChannelID: "channel1", VideoID: "vid2", Title: "finished stream", Published: published}
	chans := &mocks.ChannelServiceMock{
		GetFunc: func(context.Context, string, ytfeed.Type) ([]ytfeed.Entry, error) {
			return []ytfeed.Entry{upcoming, finished}, nil
		},
	}
	downloader := &mocks.DownloaderServiceMock{
		GetFunc: func(_ context.Context, id string, fname string) (string, error) {
			if id == upcoming.VideoID {
				return "", errors.New("live event will begin in 23 hours")
			}
			fpath := filepath.Join(tempDir, fname+".mp3")
			_, err := os.Create(fpath) //nolint:gosec // test file path is safe
			require.NoError(t, err)
			return fpath, nil
		},
	}
	db, err := bolt.Open(filepath.Join(tempDir, "test.db"), 0o600, &bolt.Options{Timeout: 1 * time.Second})
	require.NoError(t, err)
	boltStore := &store.BoltDB{DB: db}
	svc := Service{
		Feeds:           []FeedInfo{{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel}},
		Downloader:      downloader,
		ChannelService:  chans,
		Store:           boltStore,
		KeepPerChannel:  10,
		RSSFileStore:    RSSFileStore{Enabled: true, Location: tempDir},
		DurationService: &mocks.DurationServiceMock{FileFunc: func(string) int { return 1234 }},
	}

	require.NoError(t, boltStore.SetFirstSeen(finished, published.Add(6*time.Minute)))

	require.NoError(t, svc.procChannels(context.Background()))

	found, seen, err := boltStore.CheckFirstSeen(upcoming)
	require.NoError(t, err)
	require.True(t, found, "failed download records first sighting")
	assert.WithinDuration(t, time.Now(), seen, time.Second)

	res, err := boltStore.Load("channel1", 10)
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, "vid2", res[0].VideoID)
	assert.WithinDuration(t, time.Now(), res[0].Published, time.Second, "first seen soon after published, date reset")
	found, _, err = boltStore.CheckFirstSeen(finished)
	require.NoError(t, err)
	assert.False(t, found, "first sighting dropped once processed")
}

func TestService_procChannelsIsAllowedFilter(t *testing.T) {
	tempDir := t.TempDir()

	chans := &mocks.ChannelServiceMock{
		GetFunc: func(_ context.Context, chanID string, _ ytfeed.Type) ([]ytfeed.Entry, error) {
			return []ytfeed.Entry{
				{ChannelID: chanID, VideoID: "vid1", Title: "Prefix1: title1", Published: time.Now()},
				{ChannelID: chanID, VideoID: "vid2", Title: "Prefix2: title2", Published: time.Now()},
				{ChannelID: chanID, VideoID: "vid3", Title: "Prefix2: title3", Published: time.Now()},
			}, nil
		},
	}
	downloader := &mocks.DownloaderServiceMock{
		GetFunc: func(_ context.Context, _ string, fname string) (string, error) {
			return filepath.Join(tempDir, fname+".mp3"), nil
		},
	}

	duration := &mocks.DurationServiceMock{
		FileFunc: func(string) int {
			return 1234
		},
	}

	tmpfile := filepath.Join(tempDir, "test.db")

	db, err := bolt.Open(tmpfile, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	boltStore := &store.BoltDB{DB: db}
	svc := Service{
		Feeds: []FeedInfo{
			{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel, Filter: FeedFilter{Include: "Prefix2", Exclude: "title3"}},
			{ID: "channel2", Name: "name2", Type: ytfeed.FTChannel, Filter: FeedFilter{Include: "^\\w{7}:", Exclude: "\\w+3$"}},
		},
		Downloader:      downloader,
		ChannelService:  chans,
		Store:           boltStore,
		KeepPerChannel:  10,
		RSSFileStore:    RSSFileStore{Enabled: true, Location: tempDir},
		DurationService: duration,
	}

	require.NoError(t, svc.procChannels(context.Background()))
	require.NoError(t, svc.procChannels(context.Background()))

	require.Len(t, chans.GetCalls(), 4)
	assert.Equal(t, "channel1", chans.GetCalls()[0].ChanID)
	assert.Equal(t, ytfeed.FTChannel, chans.GetCalls()[0].FeedType)
	assert.Equal(t, "channel2", chans.GetCalls()[1].ChanID)
	assert.Equal(t, ytfeed.FTChannel, chans.GetCalls()[1].FeedType)
	assert.Equal(t, "channel1", chans.GetCalls()[2].ChanID)
	assert.Equal(t, "channel2", chans.GetCalls()[3].ChanID)

	res, err := boltStore.Load("channel1", 10)
	require.NoError(t, err)
	assert.Len(t, res, 1, "one entry for channel1, skipped irrelevant ones")
	assert.Equal(t, "vid2", res[0].VideoID)

	res, err = boltStore.Load("channel2", 10)
	require.NoError(t, err)
	assert.Len(t, res, 2, "two entries for channel2, skipped irrelevant one")
	assert.Equal(t, "vid2", res[0].VideoID)
	assert.Equal(t, "vid1", res[1].VideoID)

	require.Len(t, downloader.GetCalls(), 3)
	require.Equal(t, "vid2", downloader.GetCalls()[0].ID)
	require.Equal(t, "vid1", downloader.GetCalls()[1].ID)
	require.Equal(t, "vid2", downloader.GetCalls()[2].ID)
	require.NotEmpty(t, downloader.GetCalls()[0].Fname)

	rssData, err := os.ReadFile(filepath.Join(tempDir, "channel1.xml")) //nolint:gosec // test file path
	require.NoError(t, err)
	t.Logf("%s", string(rssData))
	assert.Contains(t, string(rssData), "<guid>channel1::vid2</guid>")
	assert.Contains(t, string(rssData), "<itunes:duration>1234</itunes:duration>")

	rssData, err = os.ReadFile(filepath.Join(tempDir, "channel2.xml")) //nolint:gosec // test file path
	require.NoError(t, err)
	t.Logf("%s", string(rssData))
	assert.Contains(t, string(rssData), "<guid>channel2::vid2</guid>")
	assert.Contains(t, string(rssData), "<guid>channel2::vid1</guid>")
	assert.Contains(t, string(rssData), "<itunes:duration>1234</itunes:duration>")

	require.Len(t, duration.FileCalls(), 3)
	assert.Equal(t, filepath.Join(tempDir, "4308c33c7ddb107c2d0c13a905e4c6962001bab4.mp3"), duration.FileCalls()[0].Fname)
	assert.Equal(t, filepath.Join(tempDir, "3be877c750abb87daee80c005fe87e7a3f824fed.mp3"), duration.FileCalls()[1].Fname)
	assert.Equal(t, filepath.Join(tempDir, "648f79b3a05ececb8a37600aa0aee332f0374e01.mp3"), duration.FileCalls()[2].Fname)
}

func TestService_removeOldFailed(t *testing.T) {
	// regression: audio was deleted even when the store kept its records
	file := filepath.Join(t.TempDir(), "old.mp3")
	require.NoError(t, os.WriteFile(file, []byte("audio"), 0o600))
	svc := Service{
		Store: &mocks.StoreServiceMock{
			RemoveOldFunc: func(string, int) ([]string, error) { return []string{file}, errors.New("no space left on device") },
		},
		KeepPerChannel: 10,
	}

	assert.Equal(t, 0, svc.removeOld(FeedInfo{ID: "channel1", Name: "name1"}))
	assert.FileExists(t, file)
}

func TestService_RSSFeed(t *testing.T) {
	storeSvc := &mocks.StoreServiceMock{
		LoadFunc: func(string, int) ([]ytfeed.Entry, error) {
			res := []ytfeed.Entry{
				{ChannelID: "channel1", VideoID: "vid1", Title: "title1", File: "/tmp/file1.mp3"},
				{ChannelID: "channel1", VideoID: "vid2", Title: "title2", File: "/tmp/file2.mp3"},
			}
			res[0].Link.Href = "http://example.com/v1"
			res[1].Link.Href = "http://example.com/v2"
			res[0].Author.URI = "http://example.com/c1"
			res[0].Media.Thumbnail.URL = "http://example.com/thumb.jpg"
			return res, nil
		},
	}

	svc := Service{
		Feeds: []FeedInfo{
			{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel},
			{ID: "channel2", Name: "name2", Type: ytfeed.FTPlaylist},
		},
		Store:          storeSvc,
		RootURL:        "http://localhost:8080/yt",
		KeepPerChannel: 10,
		SkipShorts:     time.Second * 60,
	}

	res, err := svc.RSSFeed(FeedInfo{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel})
	require.NoError(t, err)
	t.Logf("%v", res)

	assert.Contains(t, res, `<rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd" xmlns:media="http://search.yahoo.com/mrss/">`)
	assert.Contains(t, res, `<enclosure url="http://localhost:8080/yt/file1.mp3"`)
	assert.Contains(t, res, `<enclosure url="http://localhost:8080/yt/file1.mp3"`)
	assert.Contains(t, res, `<guid>channel1::vid1</guid>`)
	assert.Contains(t, res, `<guid>channel1::vid2</guid>`)
	assert.NotContains(t, res, `<guid>channel1::vid3</guid>`, "skipped short video")
	assert.Contains(t, res, `<link>http://example.com/v1</link>`)
	assert.Contains(t, res, `<link>http://example.com/v2</link>`)
	assert.Contains(t, res, `<link>http://example.com/c1</link>`)
	assert.Contains(t, res, `<itunes:image href="http://example.com/thumb.jpg"></itunes:image>`)
	assert.Contains(t, res, `<media:thumbnail url="http://example.com/thumb.jpg"></media:thumbnail>`)
}

func TestService_RSSFeedNoEntries(t *testing.T) {
	storeSvc := &mocks.StoreServiceMock{LoadFunc: func(string, int) ([]ytfeed.Entry, error) { return nil, nil }}
	svc := Service{Store: storeSvc, KeepPerChannel: 10}

	res, err := svc.RSSFeed(FeedInfo{ID: "channel1", Name: "name1", Language: "en", Type: ytfeed.FTChannel})
	require.NoError(t, err)
	assert.NotContains(t, res, "<item>")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(res)) }))
	defer ts.Close()
	rss, err := rssfeed.Parse(ts.URL)
	require.NoError(t, err)
	assert.Equal(t, "name1", rss.Title)
	assert.Equal(t, "en", rss.Language)
	assert.Equal(t, "https://www.youtube.com/channel/channel1", rss.Link)
	assert.NotEmpty(t, rss.PubDate)
	assert.Empty(t, rss.ItemList)

	res, err = svc.RSSFeed(FeedInfo{ID: "list1", Name: "name1", Type: ytfeed.FTPlaylist})
	require.NoError(t, err)
	assert.Contains(t, res, "<link>https://www.youtube.com/playlist?list=list1</link>")
}

func TestService_RSSFeedPlayList(t *testing.T) {
	storeSvc := &mocks.StoreServiceMock{
		LoadFunc: func(string, int) ([]ytfeed.Entry, error) {
			res := []ytfeed.Entry{
				{ChannelID: "channel1", VideoID: "vid1", Title: "title1", File: "/tmp/file1.mp3"},
				{ChannelID: "channel1", VideoID: "vid2", Title: "title2", File: "/tmp/file2.mp3"},
			}
			res[0].Link.Href = "http://example.com/v1"
			res[1].Link.Href = "http://example.com/v2"
			res[0].Author.URI = "http://example.com/c1"
			return res, nil
		},
	}

	svc := Service{
		Feeds: []FeedInfo{
			{ID: "channel1", Name: "name1", Type: ytfeed.FTPlaylist},
			{ID: "channel2", Name: "name2", Type: ytfeed.FTPlaylist},
		},
		Store:          storeSvc,
		RootURL:        "http://localhost:8080/yt",
		KeepPerChannel: 10,
	}

	res, err := svc.RSSFeed(FeedInfo{ID: "channel1", Name: "name1", Type: ytfeed.FTPlaylist})
	require.NoError(t, err)
	t.Logf("%v", res)

	assert.Contains(t, res, `<enclosure url="http://localhost:8080/yt/file1.mp3"`)
	assert.Contains(t, res, `<enclosure url="http://localhost:8080/yt/file1.mp3"`)
	assert.Contains(t, res, `<guid>channel1::vid1</guid>`)
	assert.Contains(t, res, `<guid>channel1::vid2</guid>`)
	assert.Contains(t, res, `<link>http://example.com/v1</link>`)
	assert.Contains(t, res, `<link>http://example.com/v2</link>`)
	assert.Contains(t, res, `<link>https://www.youtube.com/playlist?list=channel1</link>`)
}

func TestService_makeFileName(t *testing.T) {
	tbl := []struct {
		entry ytfeed.Entry
		res   string
	}{
		{
			entry: ytfeed.Entry{ChannelID: "channel1", VideoID: "vid1", Title: "title1"},
			res:   "e4650bb3d770eed60faad7ffbed5f33ffb1b89fa",
		},
		{
			entry: ytfeed.Entry{ChannelID: "channel1", VideoID: "vid2", Title: "title2"},
			res:   "4308c33c7ddb107c2d0c13a905e4c6962001bab4",
		},
		{
			entry: ytfeed.Entry{ChannelID: "channel2", VideoID: "vid1", Title: "title1"},
			res:   "3be877c750abb87daee80c005fe87e7a3f824fed",
		},
		{
			entry: ytfeed.Entry{ChannelID: "channel2", VideoID: "vid2", Title: "title2"},
			res:   "648f79b3a05ececb8a37600aa0aee332f0374e01",
		},
		{
			entry: ytfeed.Entry{ChannelID: "channel2", VideoID: "vid2", Title: "title2"},
			res:   "648f79b3a05ececb8a37600aa0aee332f0374e01",
		},
	}

	svc := Service{}
	for i, tt := range tbl {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			assert.Equal(t, tt.res, svc.makeFileName(tt.entry))
		})
	}
}

func TestService_update(t *testing.T) {
	duration := &mocks.DurationServiceMock{
		FileFunc: func(string) int {
			return 1234
		},
	}

	notSeen := &mocks.StoreServiceMock{CheckFirstSeenFunc: func(ytfeed.Entry) (bool, time.Time, error) {
		return false, time.Time{}, nil
	}}
	svc := Service{DurationService: duration, Store: notSeen}

	{ // update with reset pub time
		inpEntry := ytfeed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid1",
			Updated:   time.Now().Add(time.Minute * -1),
			Published: time.Now().Add(time.Hour * -1),
			Title:     "something",
		}

		res := svc.update(inpEntry, "/tmp/audio.mp3", FeedInfo{ID: "f1", Name: "feed1"})
		t.Logf("%+v", res)
		assert.Equal(t, 1234, res.Duration)
		assert.Less(t, time.Since(res.Published), time.Second, "published time was reset")
		assert.Equal(t, "feed1: something", res.Title)
	}

	{ // update with altering title for dedup
		inpEntry := ytfeed.Entry{
			ChannelID: "chan1",
			VideoID:   "vid1",
			Updated:   time.Now().Add(time.Minute * -1),
			Published: time.Now().Add(time.Hour * -1),
			Title:     `Сергей Пархоменко на канале “Живой Гвоздь” в программме “Персонально ваш”. 06.04.2022`,
		}
		res := svc.update(inpEntry, "/tmp/audio.mp3", FeedInfo{ID: "f1", Name: "Сергей Пархоменко"})
		t.Logf("%+v", res)
		assert.Equal(t, 1234, res.Duration)
		assert.Less(t, time.Since(res.Published), time.Second, "published time was reset")
		assert.Equal(t, "Сергей Пархоменко на канале “Живой Гвоздь” в программме “Персонально ваш”. 06.04.2022", res.Title)
	}

	{ // regression: a live stream scheduled over 24h before it ended kept the scheduling time
		published := time.Now().Add(time.Hour * -26)
		svc.Store = &mocks.StoreServiceMock{CheckFirstSeenFunc: func(ytfeed.Entry) (bool, time.Time, error) {
			return true, published.Add(time.Minute * 6), nil
		}}
		inpEntry := ytfeed.Entry{ChannelID: "chan1", VideoID: "vid1", Published: published, Title: "live stream"}
		res := svc.update(inpEntry, "/tmp/audio.mp3", FeedInfo{ID: "f1", Name: "feed1"})
		assert.Less(t, time.Since(res.Published), time.Second, "published time was reset")
	}

	{
		published := time.Now().Add(time.Hour * -24 * 3)
		svc.Store = &mocks.StoreServiceMock{CheckFirstSeenFunc: func(ytfeed.Entry) (bool, time.Time, error) {
			return true, published.Add(time.Minute * 5), nil
		}}
		inpEntry := ytfeed.Entry{ChannelID: "chan1", VideoID: "vid1", Published: published, Title: "held back by outage"}
		res := svc.update(inpEntry, "/tmp/audio.mp3", FeedInfo{ID: "f1", Name: "feed1"})
		assert.Less(t, time.Since(res.Published), time.Second, "published time was reset")
	}

	{
		published := time.Now().Add(time.Hour * -24 * 5)
		svc.Store = &mocks.StoreServiceMock{CheckFirstSeenFunc: func(ytfeed.Entry) (bool, time.Time, error) {
			return true, time.Now(), nil
		}}
		inpEntry := ytfeed.Entry{ChannelID: "chan1", VideoID: "vid1", Updated: time.Now().Add(-time.Hour), Published: published,
			Title: "old video, recently edited"}
		res := svc.update(inpEntry, "/tmp/audio.mp3", FeedInfo{ID: "f1", Name: "feed1"})
		assert.True(t, res.Published.Equal(published), "published time kept")
	}

	{
		published := time.Now().Add(time.Hour * -24 * 5)
		svc.Store = &mocks.StoreServiceMock{CheckFirstSeenFunc: func(ytfeed.Entry) (bool, time.Time, error) {
			return false, time.Time{}, errors.New("db failure")
		}}
		inpEntry := ytfeed.Entry{ChannelID: "chan1", VideoID: "vid1", Published: published, Title: "old video"}
		res := svc.update(inpEntry, "/tmp/audio.mp3", FeedInfo{ID: "f1", Name: "feed1"})
		assert.True(t, res.Published.Equal(published), "published time kept")
	}
}

func TestService_totalEntriesToKeep(t *testing.T) {
	svc := Service{
		Feeds: []FeedInfo{
			{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel, Keep: 5},
			{ID: "channel2", Name: "name2", Type: ytfeed.FTPlaylist},
		},
		RootURL:        "http://localhost:8080/yt",
		KeepPerChannel: 10,
	}

	assert.Equal(t, 15, svc.totalEntriesToKeep())
}

func TestService_countAllEntries(t *testing.T) {
	storeSvc := &mocks.StoreServiceMock{
		LoadFunc: func(channelID string, _ int) ([]ytfeed.Entry, error) {
			switch channelID {
			case "channel1":
				return []ytfeed.Entry{{}, {}, {}}, nil
			case "channel2":
				return []ytfeed.Entry{{}, {}}, nil
			default:
				t.Fatalf("unexpected channelID: %s", channelID)
			}
			return nil, nil
		},
	}

	svc := Service{
		Feeds: []FeedInfo{
			{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel, Keep: 5},
			{ID: "channel2", Name: "name2", Type: ytfeed.FTPlaylist},
		},
		Store:          storeSvc,
		KeepPerChannel: 10,
	}

	assert.Equal(t, 5, svc.countAllEntries())
	assert.Len(t, storeSvc.LoadCalls(), 2)
	assert.Equal(t, 5, storeSvc.LoadCalls()[0].MaX)
	assert.Equal(t, 10, storeSvc.LoadCalls()[1].MaX)
}

func TestService_oldestEntry(t *testing.T) {
	dt := time.Date(2022, 4, 11, 11, 35, 17, 0, time.UTC)
	storeSvc := &mocks.StoreServiceMock{
		LoadFunc: func(channelID string, _ int) ([]ytfeed.Entry, error) {
			switch channelID {
			case "channel1":
				return []ytfeed.Entry{
					{Title: "t1", Published: dt.Add(4 * time.Hour)},
					{Title: "t2", Published: dt.Add(3 * time.Hour)},
					{Title: "t3", Published: dt.Add(2 * time.Hour)},
				}, nil
			case "channel2":

				return []ytfeed.Entry{
					{Title: "t21", Published: dt.Add(5 * time.Hour)},
					{Title: "t22", Published: dt.Add(2 * time.Hour)},
					{Title: "t23", Published: dt.Add(1 * time.Hour)},
				}, nil
			default:
				t.Fatalf("unexpected channelID: %s", channelID)
			}
			return nil, nil
		},
	}

	{
		svc := Service{
			Feeds: []FeedInfo{
				{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel, Keep: 5},
				{ID: "channel2", Name: "name2", Type: ytfeed.FTPlaylist},
			},
			Store:          storeSvc,
			KeepPerChannel: 10,
		}

		res := svc.oldestEntry()
		assert.Equal(t, "t23", res.Title)
	}

	assert.Len(t, storeSvc.LoadCalls(), 2)
	assert.Equal(t, 5, storeSvc.LoadCalls()[0].MaX)
	assert.Equal(t, 10, storeSvc.LoadCalls()[1].MaX)
}

func TestService_newestEntry(t *testing.T) {
	dt := time.Date(2022, 4, 11, 11, 35, 17, 0, time.UTC)
	storeSvc := &mocks.StoreServiceMock{
		LoadFunc: func(channelID string, _ int) ([]ytfeed.Entry, error) {
			switch channelID {
			case "channel1":
				return []ytfeed.Entry{
					{Title: "t1", Published: dt.Add(4 * time.Hour)},
					{Title: "t2", Published: dt.Add(3 * time.Hour)},
					{Title: "t3", Published: dt.Add(2 * time.Hour)},
				}, nil
			case "channel2":

				return []ytfeed.Entry{
					{Title: "t21", Published: dt.Add(5 * time.Hour)},
					{Title: "t22", Published: dt.Add(2 * time.Hour)},
					{Title: "t23", Published: dt.Add(1 * time.Hour)},
				}, nil
			default:
				t.Fatalf("unexpected channelID: %s", channelID)
			}
			return nil, nil
		},
	}

	{
		svc := Service{
			Feeds: []FeedInfo{
				{ID: "channel1", Name: "name1", Type: ytfeed.FTChannel, Keep: 5},
				{ID: "channel2", Name: "name2", Type: ytfeed.FTPlaylist},
			},
			Store:          storeSvc,
			KeepPerChannel: 10,
		}

		res := svc.newestEntry()
		assert.Equal(t, "t21", res.Title)
	}

	assert.Len(t, storeSvc.LoadCalls(), 2)
	assert.Equal(t, 1, storeSvc.LoadCalls()[0].MaX)
	assert.Equal(t, 1, storeSvc.LoadCalls()[1].MaX)
}

func TestService_RemoveEntry(t *testing.T) {
	dir := t.TempDir()
	notEmptyDir := filepath.Join(dir, "sub")
	require.NoError(t, os.MkdirAll(filepath.Join(notEmptyDir, "x"), 0o700))
	audioFile := filepath.Join(dir, "audio.mp3")

	tests := []struct {
		name     string
		files    []string
		resetErr error
		storeErr error
		removed  bool
		err      string
		gone     bool
	}{
		{name: "removes entry and file", files: []string{audioFile}, removed: true, gone: true},
		{name: "several records of the same file", files: []string{audioFile, audioFile}, removed: true, gone: true},
		{name: "missing file", files: []string{filepath.Join(dir, "nope.mp3")}, removed: true},
		{name: "empty file path", files: []string{""}, removed: true},
		{name: "no such entry", files: nil, removed: false},
		{name: "failed file does not stop the rest", files: []string{notEmptyDir, audioFile}, removed: true, gone: true,
			err: "failed to remove file " + notEmptyDir},
		{name: "store failed", storeErr: errors.New("oh my"), err: "failed to remove entry vid1: oh my"},
		{name: "reset failed", resetErr: errors.New("oh my"), err: "failed to reset processed entry vid1: oh my"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(audioFile, []byte("audio"), 0o600))
			storeSvc := &mocks.StoreServiceMock{
				ResetProcessedFunc: func(ytfeed.Entry) error { return tt.resetErr },
				RemoveFunc:         func(ytfeed.Entry) ([]string, error) { return tt.files, tt.storeErr },
			}
			svc := Service{Store: storeSvc}
			entry := ytfeed.Entry{ChannelID: "chan1", VideoID: "vid1"}

			removed, err := svc.RemoveEntry(entry)
			if tt.err != "" {
				require.ErrorContains(t, err, tt.err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.removed, removed)

			_, statErr := os.Stat(audioFile)
			assert.Equal(t, tt.gone, os.IsNotExist(statErr))

			require.Len(t, storeSvc.ResetProcessedCalls(), 1)
			assert.Equal(t, entry, storeSvc.ResetProcessedCalls()[0].Entry)
			if tt.resetErr != nil {
				assert.Empty(t, storeSvc.RemoveCalls())
				return
			}
			require.Len(t, storeSvc.RemoveCalls(), 1)
			assert.Equal(t, entry, storeSvc.RemoveCalls()[0].Entry)
		})
	}
}

func TestService_RemoveEntrySavedRSS(t *testing.T) {
	setup := func(t *testing.T) (svc *Service, rssFile string) {
		t.Helper()
		db, err := bolt.Open(filepath.Join(t.TempDir(), "test.db"), 0o600, &bolt.Options{Timeout: time.Second})
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		st := &store.BoltDB{DB: db}
		for i, id := range []string{"vid1", "vid2", "vid3"} {
			ts := time.Date(2026, time.March, 1+i, 0, 0, 0, 0, time.UTC)
			_, err = st.Save(ytfeed.Entry{ChannelID: "chan1", VideoID: id, Title: id, Published: ts})
			require.NoError(t, err)
			_, err = st.Save(ytfeed.Entry{ChannelID: "unconfigured", VideoID: id, Title: id, Published: ts})
			require.NoError(t, err)
		}
		rssDir := filepath.Join(t.TempDir(), "rss")
		svc = &Service{
			Store: st, KeepPerChannel: 1, RSSFileStore: RSSFileStore{Enabled: true, Location: rssDir},
			Feeds: []FeedInfo{{ID: "chan1", Name: "name1", Keep: 5}, {ID: "unused", Name: "name2"}},
		}
		return svc, filepath.Join(rssDir, "chan1.xml")
	}

	readRSS := func(t *testing.T, rssFile string) string {
		t.Helper()
		data, err := fs.ReadFile(os.DirFS(filepath.Dir(rssFile)), filepath.Base(rssFile))
		require.NoError(t, err)
		return string(data)
	}

	t.Run("removed entry leaves the file", func(t *testing.T) {
		svc, rssFile := setup(t)
		removed, err := svc.RemoveEntry(ytfeed.Entry{ChannelID: "chan1", VideoID: "vid2"})
		require.NoError(t, err)
		assert.True(t, removed)
		data := readRSS(t, rssFile)
		assert.Contains(t, data, "<title>name1</title>")
		assert.Contains(t, data, "chan1::vid1")
		assert.NotContains(t, data, "chan1::vid2")
		assert.Contains(t, data, "chan1::vid3")
	})

	t.Run("last entry removed", func(t *testing.T) {
		svc, rssFile := setup(t)
		for _, id := range []string{"vid1", "vid2", "vid3"} {
			_, err := svc.RemoveEntry(ytfeed.Entry{ChannelID: "chan1", VideoID: id})
			require.NoError(t, err)
		}
		data := readRSS(t, rssFile)
		assert.Contains(t, data, "<title>name1</title>")
		assert.NotContains(t, data, "<item>")
	})

	t.Run("retry after a failed write", func(t *testing.T) {
		svc, rssFile := setup(t)
		require.NoError(t, os.MkdirAll(rssFile, 0o700))
		removed, err := svc.RemoveEntry(ytfeed.Entry{ChannelID: "chan1", VideoID: "vid2"})
		require.ErrorContains(t, err, "failed to save rss for name1")
		assert.True(t, removed)

		require.NoError(t, os.Remove(rssFile))
		removed, err = svc.RemoveEntry(ytfeed.Entry{ChannelID: "chan1", VideoID: "vid2"})
		require.NoError(t, err)
		assert.False(t, removed)
		data := readRSS(t, rssFile)
		assert.NotContains(t, data, "chan1::vid2")
	})

	t.Run("parallel removals keep the latest", func(t *testing.T) {
		var lock sync.Mutex
		var loads int
		left := []ytfeed.Entry{{ChannelID: "chan1", VideoID: "vid1"}, {ChannelID: "chan1", VideoID: "vid2"}}
		firstLoaded, secondDone := make(chan struct{}), make(chan struct{})
		storeSvc := &mocks.StoreServiceMock{
			ResetProcessedFunc: func(ytfeed.Entry) error { return nil },
			RemoveFunc: func(entry ytfeed.Entry) ([]string, error) {
				lock.Lock()
				defer lock.Unlock()
				left = slices.DeleteFunc(slices.Clone(left), func(e ytfeed.Entry) bool { return e.VideoID == entry.VideoID })
				return []string{""}, nil
			},
			LoadFunc: func(string, int) ([]ytfeed.Entry, error) {
				lock.Lock()
				res := left
				loads++
				first := loads == 1
				lock.Unlock()
				if first {
					close(firstLoaded)
					select {
					case <-secondDone:
					case <-time.After(100 * time.Millisecond):
					}
				}
				return res, nil
			},
		}
		rssDir := t.TempDir()
		svc := Service{
			Store: storeSvc, KeepPerChannel: 5, RSSFileStore: RSSFileStore{Enabled: true, Location: rssDir},
			Feeds: []FeedInfo{{ID: "chan1", Name: "name1"}},
		}

		var wg sync.WaitGroup
		wg.Go(func() {
			_, err := svc.RemoveEntry(ytfeed.Entry{ChannelID: "chan1", VideoID: "vid1"})
			assert.NoError(t, err)
		})
		<-firstLoaded
		_, err := svc.RemoveEntry(ytfeed.Entry{ChannelID: "chan1", VideoID: "vid2"})
		require.NoError(t, err)
		close(secondDone)
		wg.Wait()
		assert.NotContains(t, readRSS(t, filepath.Join(rssDir, "chan1.xml")), "<item>")
	})

	t.Run("no file for other channels", func(t *testing.T) {
		svc, rssFile := setup(t)
		removed, err := svc.RemoveEntry(ytfeed.Entry{ChannelID: "unconfigured", VideoID: "vid1"})
		require.NoError(t, err)
		assert.True(t, removed)
		removed, err = svc.RemoveEntry(ytfeed.Entry{ChannelID: "unused", VideoID: "vid1"})
		require.NoError(t, err)
		assert.False(t, removed)
		assert.NoDirExists(t, filepath.Dir(rssFile))
	})
}

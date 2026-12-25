package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/umputun/feed-master/app/config"
	"github.com/umputun/feed-master/app/youtube"
	ytfeed "github.com/umputun/feed-master/app/youtube/feed"
)

func TestMakeTwitter(t *testing.T) {
	opts := options{
		TwitterConsumerKey:    "a",
		TwitterConsumerSecret: "b",
		TwitterAccessToken:    "c",
		TwitterAccessSecret:   "d",
	}

	client := makeTwitter(opts)

	assert.Equal(t, "a", client.ConsumerKey)
	assert.Equal(t, "b", client.ConsumerSecret)
	assert.Equal(t, "c", client.AccessToken)
	assert.Equal(t, "d", client.AccessSecret)
}

func TestMakeYoutube(t *testing.T) {
	t.Run("no channels in config", func(t *testing.T) {
		db, err := makeBoltDB(filepath.Join(t.TempDir(), "test.db"))
		require.NoError(t, err)
		defer db.Close()

		conf := &config.Conf{}
		conf.YouTube.MaxItems = 5
		svc, ytStore := makeYoutube(conf, db)
		entry := ytfeed.Entry{ChannelID: "dropped", VideoID: "vid1", Title: "video 1", Published: time.Now()}
		_, err = ytStore.Save(entry)
		require.NoError(t, err)

		rss, err := svc.RSSFeed(youtube.FeedInfo{ID: "dropped"})
		require.NoError(t, err)
		assert.Contains(t, rss, "dropped::vid1")

		removed, err := svc.RemoveEntry(ytfeed.Entry{ChannelID: "dropped", VideoID: "vid1"})
		require.NoError(t, err)
		assert.True(t, removed)
		left, err := ytStore.Load("dropped", 10)
		require.NoError(t, err)
		assert.Empty(t, left)
	})

	t.Run("settings from config", func(t *testing.T) {
		conf := &config.Conf{}
		conf.YouTube.Channels = []youtube.FeedInfo{{ID: "chan1"}, {ID: "chan2"}}
		conf.YouTube.MaxItems = 7
		conf.YouTube.UpdateInterval = time.Minute
		conf.YouTube.BaseURL = "http://example.com/yt"
		conf.YouTube.RSSLocation = "var/rss"
		conf.YouTube.SkipShorts = 30 * time.Second
		conf.YouTube.YtDlpUpdate.Command = "update"
		conf.YouTube.YtDlpUpdate.Interval = time.Hour
		conf.YouTube.YtDlpUpdate.ForceOnStartup = true

		svc, ytStore := makeYoutube(conf, nil)
		assert.Equal(t, []string{"chan1", "chan2"}, ytStore.Channels)
		assert.Equal(t, conf.YouTube.Channels, svc.Feeds)
		assert.Equal(t, 7, svc.KeepPerChannel)
		assert.Equal(t, time.Minute, svc.CheckDuration)
		assert.Equal(t, "http://example.com/yt", svc.RootURL)
		assert.Equal(t, youtube.RSSFileStore{Location: "var/rss", Enabled: true}, svc.RSSFileStore)
		assert.Equal(t, 30*time.Second, svc.SkipShorts)
		assert.Equal(t, "update", svc.YtDlpUpdCommand)
		assert.Equal(t, time.Hour, svc.YtDlpUpdDuration)
		assert.True(t, svc.YtDlpUpdOnStart)
	})
}

func TestYtdlpUpdateStatus(t *testing.T) {
	tbl := []struct {
		name      string
		cmd       string
		interval  time.Duration
		onStartup bool
		want      string
	}{
		{"no command", "", time.Hour, true, "disabled, no command set"},
		{"startup and interval", "pip -U yt-dlp", 24 * time.Hour, true, "on startup and every 24h0m0s"},
		{"startup only", "pip -U yt-dlp", 0, true, "on startup only, no interval set"},
		{"interval only", "pip -U yt-dlp", 24 * time.Hour, false, "every 24h0m0s"},
		{"command never runs", "pip -U yt-dlp", 0, false, "never, command set but force_on_startup is false and no interval given"},
	}

	for _, tt := range tbl {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ytdlpUpdateStatus(tt.cmd, tt.interval, tt.onStartup))
		})
	}
}

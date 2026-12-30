package api

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/go-pkgz/lcw/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/umputun/feed-master/app/api/mocks"
	"github.com/umputun/feed-master/app/config"
	"github.com/umputun/feed-master/app/feed"
	"github.com/umputun/feed-master/app/youtube"
	ytfeed "github.com/umputun/feed-master/app/youtube/feed"
)

func TestServer_Run(t *testing.T) {
	s := Server{Version: "1.0", TemplLocation: "../webapp/templates/*"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	port := rand.Intn(10000) + 4000 //nolint:gosec // math/rand is fine for test port selection
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(time.Millisecond * 100)
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Get(fmt.Sprintf("http://localhost:%d/ping", port))
		if !assert.NoError(t, err) {
			return
		}
		defer resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		t.Logf("%+v", resp.Header)
		assert.Equal(t, "1.0", resp.Header.Get("App-Version"))
		assert.Equal(t, "feed-master", resp.Header.Get("App-Name"))
	}()
	s.Run(ctx, port)
	<-done
}

func TestServer_getFeedCtrl(t *testing.T) {
	store := &mocks.StoreMock{
		LoadFunc: func(string, int, bool) ([]feed.Item, error) {
			return []feed.Item{
				{
					GUID:        "guid1",
					Title:       "title1",
					Link:        "http://example.com/link1",
					Description: "some description1",
					Enclosure: feed.Enclosure{
						URL:    "http://example.com/enclosure1",
						Type:   "audio/mpeg",
						Length: 12345,
					},
				},
				{
					GUID:        "guid2",
					Title:       "title2",
					Link:        "http://example.com/link2",
					Description: "some description2",
					Enclosure: feed.Enclosure{
						URL:    "http://example.com/enclosure2",
						Type:   "audio/mpeg",
						Length: 12346,
					},
				},
			}, nil
		},
	}

	s := Server{
		Version:       "1.0",
		TemplLocation: "../webapp/templates/*",
		Store:         store,
		cache:         lcw.NewNopCache[[]byte](),
		Conf: config.Conf{
			Feeds: map[string]config.Feed{
				"feed1": {
					Title:       "feed1",
					Language:    "ru-ru",
					Description: "this is feed1",
					Link:        "http://example.com/feed1",
					Author:      "Feed Master",
					OwnerEmail:  "test@email.com",
				},
				"feed2": {
					Title: "feed2",
				},
			},
		},
	}
	ts := httptest.NewServer(s.router())
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/rss/feed1")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	body := string(respBody)
	t.Logf("resp body: %s", body)
	assert.Contains(t, body, "<title>feed1</title>")
	assert.Contains(t, body, "<language>ru-ru</language>")
	assert.Contains(t, body, " <description>this is feed1</description>")
	assert.Contains(t, body, "<itunes:author>Feed Master</itunes:author>")
	assert.Contains(t, body, "<itunes:explicit>no</itunes:explicit>")
	assert.Contains(t, body, "<itunes:email>test@email.com</itunes:email>")
	assert.Contains(t, body, "<itunes:name>Feed Master</itunes:name>")
	assert.Contains(t, body, "<guid>guid1</guid>")
	assert.Contains(t, body, "<title>title1</title>")
	assert.Contains(t, body, "<link>http://example.com/link1</link>")
	assert.Contains(t, body, "<description>some description1</description>")
	assert.Contains(t, body, `<enclosure url="http://example.com/enclosure1" length="12345" type="audio/mpeg"></enclosure>`)
	assert.NotContains(t, body, `<itunes:image href=""></itunes:image>`)
	assert.NotContains(t, body, `<media:thumbnail url=""></media:thumbnail>`)

	assert.Len(t, store.LoadCalls(), 1)
	assert.Equal(t, "feed1", store.LoadCalls()[0].FmFeed)
}

func TestServer_getFeedCtrlNoItems(t *testing.T) {
	store := &mocks.StoreMock{LoadFunc: func(string, int, bool) ([]feed.Item, error) { return nil, nil }}
	conf := config.Conf{Feeds: map[string]config.Feed{"feed1": {Title: "feed1"}}}
	ts := httptest.NewServer(setupTestServer(t, conf, store, nil).router())
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/rss/feed1")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, string(body), "<title>feed1</title>")
	assert.Regexp(t, `<pubDate>.+</pubDate>`, string(body))
	assert.NotContains(t, string(body), "<item>")
}

func TestServer_getFeedCtrlExtendDateTitle(t *testing.T) {
	store := &mocks.StoreMock{
		LoadFunc: func(string, int, bool) ([]feed.Item, error) {
			return []feed.Item{
				{
					GUID:        "guid1",
					Title:       "title1",
					Link:        "http://example.com/link1",
					Description: "some description1",
					DT:          time.Date(2022, time.April, 3, 16, 30, 0, 0, time.UTC),
					Enclosure: feed.Enclosure{
						URL:    "http://example.com/enclosure1",
						Type:   "audio/mpeg",
						Length: 12345,
					},
				},
				{
					GUID:        "guid2",
					Title:       "title2",
					Link:        "http://example.com/link2",
					Description: "some description2",
					Enclosure: feed.Enclosure{
						URL:    "http://example.com/enclosure2",
						Type:   "audio/mpeg",
						Length: 12346,
					},
				},
			}, nil
		},
	}

	s := Server{
		Version:       "1.0",
		TemplLocation: "../webapp/templates/*",
		Store:         store,
		cache:         lcw.NewNopCache[[]byte](),
		Conf: config.Conf{
			Feeds: map[string]config.Feed{
				"feed1": {
					Title:           "feed1",
					Language:        "ru-ru",
					Description:     "this is feed1",
					Link:            "http://example.com/feed1",
					ExtendDateTitle: "yyyymmdd",
				},
			},
		},
	}
	ts := httptest.NewServer(s.router())
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/rss/feed1")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	body := string(respBody)
	t.Logf("resp body: %s", body)
	assert.Contains(t, body, "<title>feed1</title>")
	assert.Contains(t, body, "<language>ru-ru</language>")
	assert.Contains(t, body, " <description>this is feed1</description>")

	assert.Contains(t, body, "<guid>guid1</guid>")
	assert.Contains(t, body, "<title>title1 (2022-04-03)</title>")

	assert.Len(t, store.LoadCalls(), 1)
	assert.Equal(t, "feed1", store.LoadCalls()[0].FmFeed)
}

func TestServer_getFeedCtrlFeedImage(t *testing.T) {
	store := &mocks.StoreMock{
		LoadFunc: func(string, int, bool) ([]feed.Item, error) {
			return []feed.Item{
				{
					GUID:        "guid1",
					Title:       "title1",
					Link:        "http://example.com/link1",
					Description: "some description1",
					Enclosure: feed.Enclosure{
						URL:    "http://example.com/enclosure1",
						Type:   "audio/mpeg",
						Length: 12345,
					},
				},
				{
					GUID:        "guid2",
					Title:       "title2",
					Link:        "http://example.com/link2",
					Description: "some description2",
					Enclosure: feed.Enclosure{
						URL:    "http://example.com/enclosure2",
						Type:   "audio/mpeg",
						Length: 12346,
					},
				},
			}, nil
		},
	}

	s := Server{
		Version:       "1.0",
		TemplLocation: "../webapp/templates/*",
		Store:         store,
		cache:         lcw.NewNopCache[[]byte](),
		Conf: config.Conf{
			Feeds: map[string]config.Feed{
				"feed1": {
					Title:       "feed1",
					Language:    "ru-ru",
					Description: "this is feed1",
					Link:        "http://example.com/feed1",
				},
				"feed2": {
					Title: "feed2",
				},
			},
		},
	}
	s.Conf.System.BaseURL = "http://example.com"

	ts := httptest.NewServer(s.router())
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/rss/feed1")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	body := string(respBody)
	t.Logf("resp body: %s", body)
	assert.Contains(t, body, "<title>feed1</title>")

	assert.Contains(t, body, "<guid>guid1</guid>")
	assert.Contains(t, body, `<itunes:image href="http://example.com/images/feed1"></itunes:image>`)
	assert.Contains(t, body, `<media:thumbnail url="http://example.com/images/feed1"></media:thumbnail>`)

	assert.Len(t, store.LoadCalls(), 1)
	assert.Equal(t, "feed1", store.LoadCalls()[0].FmFeed)
}

func TestServer_regenerateRSSCtrl(t *testing.T) {
	yt := &mocks.YoutubeSvcMock{
		RSSFeedFunc: func(youtube.FeedInfo) (string, error) {
			return "blah", nil
		},
		StoreRSSFunc: func(string, string) error {
			return nil
		},
	}

	s := Server{
		Version:       "1.0",
		TemplLocation: "../webapp/templates/*",
		YoutubeSvc:    yt,
		Conf:          config.Conf{},
		AdminPasswd:   "123456",
	}
	s.Conf.YouTube.Channels = []youtube.FeedInfo{{ID: "chan1"}, {ID: "chan2"}}
	ts := httptest.NewServer(s.router())
	defer ts.Close()

	{
		req, err := http.NewRequest("POST", ts.URL+"/yt/rss/generate", bytes.NewBuffer(nil))
		require.NoError(t, err)
		req.SetBasicAuth("admin", "bad")
		resp, err := ts.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}

	{
		req, err := http.NewRequest("POST", ts.URL+"/yt/rss/generate", bytes.NewBuffer(nil))
		require.NoError(t, err)
		req.SetBasicAuth("admin", "123456")
		resp, err := ts.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	}

	require.Len(t, yt.RSSFeedCalls(), 2)
	assert.Equal(t, "chan1", yt.RSSFeedCalls()[0].Cinfo.ID)
	assert.Equal(t, "chan2", yt.RSSFeedCalls()[1].Cinfo.ID)

	require.Len(t, yt.StoreRSSCalls(), 2)
	require.Equal(t, "chan1", yt.StoreRSSCalls()[0].ChanID)
	require.Equal(t, "blah", yt.StoreRSSCalls()[0].Rss)
	require.Equal(t, "chan2", yt.StoreRSSCalls()[1].ChanID)
	require.Equal(t, "blah", yt.StoreRSSCalls()[1].Rss)
}

func TestServer_removeEntryCtrl(t *testing.T) {
	hit := func(string) (bool, error) { return true, nil }
	miss := func(string) (bool, error) { return false, nil }
	fail := func(string) (bool, error) { return false, errors.New("oh my") }
	hitFeed1 := func(fmFeed string) (bool, error) { return fmFeed == "feed1", nil }
	hitFeed1Fail := func(fmFeed string) (bool, error) {
		if fmFeed == "feed1" {
			return true, nil
		}
		return false, errors.New("oh my")
	}

	tests := []struct {
		name      string
		video     string
		passwd    string
		ytRemoved bool
		ytErr     error
		feed      func(fmFeed string) (bool, error)
		status    int
		videoID   string
		feedCalls int
	}{
		{"youtube and one feed", "vid1", "123456", true, nil, hitFeed1, http.StatusOK, "vid1", 2},
		{"youtube only", "vid1", "123456", true, nil, miss, http.StatusOK, "vid1", 2},
		{"feeds only", "vid1", "123456", false, nil, hit, http.StatusOK, "vid1", 2},
		{"nowhere", "vid1", "123456", false, nil, miss, http.StatusNotFound, "vid1", 2},
		{"full guid", "chan1::vid1", "123456", true, nil, hit, http.StatusOK, "vid1", 2},
		{"guid of another channel", "chan2::vid1", "123456", false, nil, miss, http.StatusNotFound, "chan2::vid1", 2},
		{"youtube failed", "vid1", "123456", false, errors.New("oh my"), hit, http.StatusInternalServerError, "vid1", 0},
		{"feeds failed, nothing removed", "vid1", "123456", false, nil, fail, http.StatusInternalServerError, "vid1", 2},
		{"one feed failed, another removed", "vid1", "123456", false, nil, hitFeed1Fail, http.StatusOK, "vid1", 2},
		{"wrong password", "vid1", "bad", true, nil, hit, http.StatusForbidden, "", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			yt := &mocks.YoutubeSvcMock{
				RemoveEntryFunc: func(ytfeed.Entry) (bool, error) { return tt.ytRemoved, tt.ytErr },
			}
			store := &mocks.StoreMock{
				RemoveFunc: func(fmFeed, _ string) (bool, error) { return tt.feed(fmFeed) },
			}
			s := Server{
				Version:       "1.0",
				TemplLocation: "../webapp/templates/*",
				YoutubeSvc:    yt,
				Store:         store,
				cache:         lcw.NewNopCache[[]byte](),
				Conf:          config.Conf{Feeds: map[string]config.Feed{"feed1": {}, "feed2": {}}},
				AdminPasswd:   "123456",
			}
			ts := httptest.NewServer(s.router())
			defer ts.Close()

			req, err := http.NewRequest("DELETE", ts.URL+"/yt/entry/chan1/"+tt.video, http.NoBody)
			require.NoError(t, err)
			req.SetBasicAuth("admin", tt.passwd)
			resp, err := ts.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tt.status, resp.StatusCode)

			if tt.status == http.StatusForbidden {
				assert.Empty(t, yt.RemoveEntryCalls())
				assert.Empty(t, store.RemoveCalls())
				return
			}
			require.Len(t, yt.RemoveEntryCalls(), 1)
			assert.Equal(t, ytfeed.Entry{ChannelID: "chan1", VideoID: tt.videoID}, yt.RemoveEntryCalls()[0].Entry)
			require.Len(t, store.RemoveCalls(), tt.feedCalls)
			for _, call := range store.RemoveCalls() {
				assert.Equal(t, "chan1::"+tt.videoID, call.GUID)
			}
			if tt.status == http.StatusOK {
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				assert.JSONEq(t, `{"status":"ok","removed":"`+tt.videoID+`"}`, string(body))
			}
		})
	}
}

func TestServer_removeEntryCtrlResetsCache(t *testing.T) {
	tests := []struct {
		name   string
		ytErr  error
		status int
		titles []string
	}{
		{"removed", nil, http.StatusOK, []string{"title2"}},
		{"youtube failed, feeds not touched", errors.New("oh my"), http.StatusInternalServerError, []string{"title1", "title2"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items := []feed.Item{{GUID: "chan1::vid1", Title: "title1"}, {GUID: "chan1::vid2", Title: "title2"}}
			store := &mocks.StoreMock{
				LoadFunc:   func(string, int, bool) ([]feed.Item, error) { return slices.Clone(items), nil },
				RemoveFunc: func(string, string) (bool, error) {
					items = items[1:]
					return true, nil
				},
			}
			yt := &mocks.YoutubeSvcMock{
				RemoveEntryFunc: func(ytfeed.Entry) (bool, error) { return true, tt.ytErr },
			}
			cache, err := lcw.NewExpirableCache(lcw.NewOpts[[]byte]().TTL(time.Minute))
			require.NoError(t, err)
			defer cache.Close()
			s := Server{
				YoutubeSvc:  yt,
				Store:       store,
				cache:       cache,
				Conf:        config.Conf{Feeds: map[string]config.Feed{"feed1": {}}},
				AdminPasswd: "123456",
			}
			ts := httptest.NewServer(s.router())
			defer ts.Close()

			getTitles := func() []string {
				feedResp, getErr := ts.Client().Get(ts.URL + "/rss/feed1")
				require.NoError(t, getErr)
				defer feedResp.Body.Close()
				require.Equal(t, http.StatusOK, feedResp.StatusCode)
				var rss struct {
					Titles []string `xml:"channel>item>title"`
				}
				require.NoError(t, xml.NewDecoder(feedResp.Body).Decode(&rss))
				return rss.Titles
			}
			assert.Equal(t, []string{"title1", "title2"}, getTitles())
			assert.Equal(t, []string{"title1", "title2"}, getTitles())
			require.Len(t, store.LoadCalls(), 1, "the second request is served from the cache")

			req, err := http.NewRequest("DELETE", ts.URL+"/yt/entry/chan1/vid1", http.NoBody)
			require.NoError(t, err)
			req.SetBasicAuth("admin", "123456")
			resp, err := ts.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, tt.status, resp.StatusCode)

			assert.Equal(t, tt.titles, getTitles())
			assert.Len(t, store.LoadCalls(), 2)
		})
	}
}

func TestServer_configCtrl(t *testing.T) {
	store := &mocks.StoreMock{}

	s := Server{
		Version:       "1.0",
		TemplLocation: "../webapp/templates/*",
		Store:         store,
		cache:         lcw.NewNopCache[[]byte](),
		Conf: config.Conf{
			Feeds: map[string]config.Feed{
				"feed1": {
					Title:       "feed1",
					Language:    "ru-ru",
					Description: "this is feed1",
					Link:        "http://example.com/feed1",
					Author:      "Feed Master",
					OwnerEmail:  "test@email.com",
				},
				"feed2": {
					Title: "feed2",
				},
			},
		},
	}
	ts := httptest.NewServer(s.router())
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/config")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	body := string(respBody)
	t.Logf("resp body: %s", body)
	assert.Contains(t, body, "feed1")
	assert.Contains(t, body, "feed2")
	assert.Contains(t, body, "this is feed1")
	assert.Contains(t, body, "http://example.com/feed1")
}

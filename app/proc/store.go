package proc

import (
	"bytes"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"time"

	log "github.com/go-pkgz/lgr"
	bolt "go.etcd.io/bbolt"

	"github.com/umputun/feed-master/app/feed"
)

// BoltDB store
type BoltDB struct {
	DB *bolt.DB
}

// Save to bolt, skip if found. An item with a non-empty GUID already stored under another
// pubdate counts as found, so a re-dated entry keeps its first copy and is not reported as created.
// An item is skipped too while the feed has keep newer ones, as removeOld would delete it right away.
func (b BoltDB) Save(fmFeed string, item feed.Item, keep int) (bool, error) {
	var created bool

	key, err := func() ([]byte, error) {
		ts, err := time.Parse(time.RFC1123Z, item.PubDate)
		if err != nil {
			return nil, fmt.Errorf("parse pubdate %s: %w", item.PubDate, err)
		}
		h := sha1.New()
		if _, err = h.Write([]byte(item.GUID)); err != nil {
			return nil, fmt.Errorf("hash guid %s: %w", item.GUID, err)
		}
		return fmt.Appendf(nil, "%d-%x", ts.Unix(), h.Sum(nil)), nil
	}()

	if err != nil {
		return created, err
	}

	err = b.DB.Update(func(tx *bolt.Tx) error {
		bucket, e := tx.CreateBucketIfNotExists([]byte(fmFeed))
		if e != nil {
			return fmt.Errorf("create bucket %s: %w", fmFeed, e)
		}
		if bucket.Get(key) != nil {
			return nil
		}
		if b.hasNewer(bucket, key, keep) {
			log.Printf("[DEBUG] skip %s - %s, older than %d kept items", fmFeed, item.GUID, keep)
			return nil
		}
		if item.GUID != "" && b.hasGUID(bucket, item.GUID) {
			log.Printf("[DEBUG] skip %s - %s, guid already stored under another pubdate", fmFeed, item.GUID)
			return nil
		}

		jdata, jerr := json.Marshal(&item)
		if jerr != nil {
			return fmt.Errorf("marshal item %s: %w", item.GUID, jerr)
		}

		log.Printf("[INFO] save %s - %s - %s - %s", string(key), fmFeed, item.Title, item.GUID)
		e = bucket.Put(key, jdata)
		if e != nil {
			return fmt.Errorf("put item %s: %w", item.GUID, e)
		}

		created = true
		return nil
	})

	if err != nil {
		return created, fmt.Errorf("update db: %w", err)
	}
	return created, nil
}

func (b BoltDB) hasGUID(bucket *bolt.Bucket, guid string) bool {
	c := bucket.Cursor()
	for _, v := c.First(); v != nil; _, v = c.Next() {
		var rec struct{ GUID string }
		if err := json.Unmarshal(v, &rec); err != nil {
			continue
		}
		if rec.GUID == guid {
			return true
		}
	}
	return false
}

// hasNewer compares whole keys, so that items of the same second rank in the order removeOld uses
func (b BoltDB) hasNewer(bucket *bolt.Bucket, key []byte, count int) bool {
	newer := 0
	c := bucket.Cursor()
	for k, _ := c.Last(); newer < count && bytes.Compare(k, key) > 0; k, _ = c.Prev() {
		newer++
	}
	return newer >= count
}

// Load from bold for given feed, up to max
func (b BoltDB) Load(fmFeed string, maximum int, skipJunk bool) ([]feed.Item, error) {
	var result []feed.Item

	err := b.DB.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(fmFeed))
		if bucket == nil {
			return fmt.Errorf("no bucket for %s", fmFeed)
		}
		c := bucket.Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			item := feed.Item{}
			if err := json.Unmarshal(v, &item); err != nil {
				log.Printf("[WARN] failed to unmarshal, %v", err)
				continue
			}
			if skipJunk && item.Junk {
				continue
			}
			if len(result) >= maximum {
				break
			}
			result = append(result, item)
		}
		return nil
	})
	if err != nil {
		return result, fmt.Errorf("view db: %w", err)
	}
	return result, nil
}

// Remove deletes all items matched by GUID from given feed, returns false if the feed has no such item
func (b BoltDB) Remove(fmFeed, guid string) (bool, error) {
	var keys [][]byte

	err := b.DB.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(fmFeed))
		if bucket == nil {
			return nil
		}

		// the same GUID can be stored more than once, with different pubDate
		c := bucket.Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			item := feed.Item{}
			if err := json.Unmarshal(v, &item); err != nil {
				log.Printf("[WARN] failed to unmarshal during remove, %v", err)
				continue
			}
			if item.GUID == guid {
				keys = append(keys, bytes.Clone(k))
			}
		}

		for _, k := range keys {
			log.Printf("[INFO] remove %s from %s", guid, fmFeed)
			if err := bucket.Delete(k); err != nil {
				return fmt.Errorf("delete %s: %w", guid, err)
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("update db: %w", err)
	}
	return len(keys) > 0, nil
}

func (b BoltDB) removeOld(fmFeed string, keep int) (int, error) {
	var toDelete [][]byte
	deleted := 0

	err := b.DB.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(fmFeed))
		if bucket == nil {
			return fmt.Errorf("no bucket for %s", fmFeed)
		}

		recs := 0
		c := bucket.Cursor()
		for k, _ := c.Last(); k != nil; k, _ = c.Prev() {
			recs++
			if recs > keep {
				keyCopy := make([]byte, len(k))
				copy(keyCopy, k)
				toDelete = append(toDelete, keyCopy)
			}
		}

		for _, k := range toDelete {
			if e := bucket.Delete(k); e != nil {
				return fmt.Errorf("delete key: %w", e)
			}
			deleted++
		}

		return nil
	})

	if err != nil {
		return deleted, fmt.Errorf("update db: %w", err)
	}
	return deleted, nil
}

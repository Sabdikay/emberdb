package db

import (
	"container/list"
	"sync"

	"github.com/retgere5/emberdb/pkg/pager"
)

// DefaultCacheSize is how many bytes of pages a database keeps in memory
// unless Options says otherwise.
const DefaultCacheSize = 8 << 20

// inFile stands for the image of a page in the database file, whichever
// commit wrote it. The images in the log go by the number of their commit,
// and commits count from 1.
const inFile = 0

// pageCache keeps the pages used most recently in memory. Of each page it
// holds one image, the newest that has been read or written, together with
// the commit that wrote it. A reader asks for the image that its snapshot
// needs, so one on an older snapshot gets a miss, not an image from its
// future. Offsets in the log play no part, since the log reuses them when it
// starts over.
//
// Everyone who reads a cached page shares it, so nobody may change one.
type pageCache struct {
	mu    sync.Mutex
	max   int // how many pages fit
	pages map[pager.PageID]*list.Element
	order *list.List // of *cachedPage, the page used last at the front
}

type cachedPage struct {
	id   pager.PageID
	seq  uint64 // the commit that wrote the image, or inFile
	data pager.Page
}

func newPageCache(max int) *pageCache {
	return &pageCache{max: max, pages: map[pager.PageID]*list.Element{}, order: list.New()}
}

// get returns the image of page id that commit seq wrote, or nil when the
// cache does not have that one.
func (c *pageCache) get(id pager.PageID, seq uint64) pager.Page {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.pages[id]
	if !ok {
		return nil
	}
	p := e.Value.(*cachedPage)
	if p.seq != seq {
		return nil
	}
	c.order.MoveToFront(e)
	return p.data
}

// put keeps the image of page id that commit seq wrote, unless the cache has
// a newer one, and drops the page that has gone unused the longest when there
// is no room.
func (c *pageCache) put(id pager.PageID, seq uint64, data pager.Page) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.max == 0 {
		return
	}
	if e, ok := c.pages[id]; ok {
		if p := e.Value.(*cachedPage); p.seq <= seq {
			p.seq, p.data = seq, data
			c.order.MoveToFront(e)
		}
		return
	}
	if len(c.pages) == c.max {
		c.remove(c.order.Back())
	}
	c.pages[id] = c.order.PushFront(&cachedPage{id: id, seq: seq, data: data})
}

// copied tells the cache that a checkpoint has copied the image of page id
// that commit seq wrote into the database file. If the cache has that image,
// it is now the one in the file. If it has an older one, no reader is left
// that could use it.
func (c *pageCache) copied(id pager.PageID, seq uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.pages[id]
	if !ok {
		return
	}
	switch p := e.Value.(*cachedPage); {
	case p.seq == seq:
		p.seq = inFile
	case p.seq < seq:
		c.remove(e)
	}
}

func (c *pageCache) remove(e *list.Element) {
	delete(c.pages, e.Value.(*cachedPage).id)
	c.order.Remove(e)
}

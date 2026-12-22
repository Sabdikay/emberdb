package db

import (
	"reflect"
	"testing"

	"github.com/retgere5/emberdb/pkg/pager"
)

func TestVersionIndex(t *testing.T) {
	vi := versionIndex{}
	vi.add(1, 3, 100)
	vi.add(2, 1, 200)
	vi.add(4, 3, 400)

	none := version{}
	for _, c := range []struct {
		id   pager.PageID
		seq  uint64
		want version
	}{
		{3, 0, none},
		{3, 1, version{1, 100}},
		{3, 3, version{1, 100}},
		{3, 9, version{4, 400}},
		{7, 9, none},
	} {
		if got := vi.lookup(c.id, c.seq); got != c.want {
			t.Errorf("lookup(%d, %d) = %v, want %v", c.id, c.seq, got, c.want)
		}
	}

	if got, want := vi.newestUpTo(3), []pageVersion{{1, version{2, 200}}, {3, version{1, 100}}}; !reflect.DeepEqual(got, want) {
		t.Errorf("newestUpTo(3) = %v, want %v", got, want)
	}
	if got, want := vi.newestUpTo(9), []pageVersion{{1, version{2, 200}}, {3, version{4, 400}}}; !reflect.DeepEqual(got, want) {
		t.Errorf("newestUpTo(9) = %v, want %v", got, want)
	}

	vi.dropUpTo(2)
	if got := vi.lookup(3, 3); got != none {
		t.Errorf("a dropped version is still found: %v", got)
	}
	if got, want := vi.lookup(3, 4), (version{4, 400}); got != want {
		t.Errorf("lookup(3, 4) after dropUpTo(2) = %v, want %v", got, want)
	}
	if len(vi) != 1 {
		t.Errorf("%d pages left after dropUpTo(2), want 1", len(vi))
	}
}

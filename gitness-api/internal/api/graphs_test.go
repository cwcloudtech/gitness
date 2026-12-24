package api

import (
	"reflect"
	"testing"

	"gitness-api/internal/gitx"
)

func TestMergeContributors(t *testing.T) {
	one := func(name string, days map[string]int) *gitx.Contributor {
		n := 0
		for _, c := range days {
			n += c
		}
		return &gitx.Contributor{Name: name, Commits: n, Days: days}
	}
	list := []*gitx.Contributor{one("ann", map[string]int{"2026-01-02": 1}), one("x", map[string]int{"2026-01-01": 1}), one("ann at home", map[string]int{"2026-01-01": 2, "2026-01-02": 3}), one("y", map[string]int{"2026-01-05": 4})}
	people, first := mergeContributors(list, []int64{7, 0, 7, 0})
	want := []*gitx.Contributor{one("ann", map[string]int{"2026-01-01": 2, "2026-01-02": 4}), one("x", map[string]int{"2026-01-01": 1}), one("y", map[string]int{"2026-01-05": 4})}
	if !reflect.DeepEqual(people, want) || !reflect.DeepEqual(first, []int{0, 1, 3}) {
		t.Errorf("merged into %v, first %v", people, first)
	}
	if got := dayCounts(people[0].Days); !reflect.DeepEqual(got, []dayCount{{"2026-01-01", 2}, {"2026-01-02", 4}}) {
		t.Errorf("days: %v", got)
	}
}

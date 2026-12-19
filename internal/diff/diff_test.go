package diff_test

import (
	"reflect"
	"testing"

	"github.com/aaldebs99/doppler/internal/diff"
)

type item struct {
	K string
	V int
}

func key(i item) string               { return i.K }
func equal(a, b item) bool            { return a == b }
func upd(o, n item) diff.Update[item] { return diff.Update[item]{Old: o, New: n} }

func TestCompute(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name             string
		primary, replica []item
		prune            bool
		want             diff.Plan[item]
	}{
		{name: "both empty", prune: true},
		{name: "primary only adds", primary: []item{{"b", 1}, {"a", 2}}, want: diff.Plan[item]{Adds: []item{{"a", 2}, {"b", 1}}}},
		{name: "replica only prune", replica: []item{{"b", 1}, {"a", 2}}, prune: true, want: diff.Plan[item]{Deletes: []item{{"a", 2}, {"b", 1}}}},
		{name: "replica only no prune", replica: []item{{"a", 2}}},
		{name: "equal sets", primary: []item{{"a", 1}, {"b", 2}}, replica: []item{{"b", 2}, {"a", 1}}, prune: true},
		{name: "changed field", primary: []item{{"a", 2}}, replica: []item{{"a", 1}}, want: diff.Plan[item]{Updates: []diff.Update[item]{upd(item{"a", 1}, item{"a", 2})}}},
		{
			name:    "mixed",
			primary: []item{{"c", 1}, {"a", 1}, {"b", 9}},
			replica: []item{{"d", 1}, {"b", 2}, {"a", 1}},
			prune:   true,
			want: diff.Plan[item]{
				Adds:    []item{{"c", 1}},
				Updates: []diff.Update[item]{upd(item{"b", 2}, item{"b", 9})},
				Deletes: []item{{"d", 1}},
			},
		},
		{name: "duplicate primary keys collapse", primary: []item{{"a", 1}, {"a", 2}}, want: diff.Plan[item]{Adds: []item{{"a", 1}}}},
		{name: "duplicate replica prune", primary: []item{{"a", 1}}, replica: []item{{"a", 1}, {"a", 2}}, prune: true, want: diff.Plan[item]{Deletes: []item{{"a", 2}}}},
		{name: "duplicate replica no prune", primary: []item{{"a", 1}}, replica: []item{{"a", 1}, {"a", 2}}},
		{
			name:    "sorted by key",
			primary: []item{{"z", 1}, {"m", 2}, {"a", 1}, {"y", 5}},
			replica: []item{{"y", 1}, {"b", 1}, {"x", 1}, {"q", 1}, {"m", 1}},
			prune:   true,
			want: diff.Plan[item]{
				Adds:    []item{{"a", 1}, {"z", 1}},
				Updates: []diff.Update[item]{upd(item{"m", 1}, item{"m", 2}), upd(item{"y", 1}, item{"y", 5})},
				Deletes: []item{{"b", 1}, {"q", 1}, {"x", 1}},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := diff.Compute(tc.primary, tc.replica, key, equal, tc.prune)
			if len(got.Adds) == 0 && len(tc.want.Adds) == 0 {
				got.Adds = tc.want.Adds
			}
			if len(got.Updates) == 0 && len(tc.want.Updates) == 0 {
				got.Updates = tc.want.Updates
			}
			if len(got.Deletes) == 0 && len(tc.want.Deletes) == 0 {
				got.Deletes = tc.want.Deletes
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPlan_EmptyAndLen(t *testing.T) {
	t.Parallel()
	var p diff.Plan[int]
	if !p.Empty() || p.Len() != 0 {
		t.Errorf("zero plan: Empty=%v Len=%d", p.Empty(), p.Len())
	}
	p = diff.Plan[int]{Adds: []int{1}, Updates: []diff.Update[int]{{Old: 1, New: 2}}, Deletes: []int{3, 4}}
	if p.Empty() || p.Len() != 4 {
		t.Errorf("plan: Empty=%v Len=%d", p.Empty(), p.Len())
	}
}

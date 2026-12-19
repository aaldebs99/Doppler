// Package diff computes the keyed difference between a primary and a replica
// collection, producing the adds, updates and deletes needed to converge.
package diff

import (
	"slices"
	"strings"
)

// Update pairs the replica's current value with the primary's desired value.
type Update[T any] struct{ Old, New T }

// Plan is the set of changes that makes a replica match its primary.
type Plan[T any] struct {
	Adds    []T
	Updates []Update[T]
	Deletes []T
}

// Empty reports whether the plan contains no changes.
func (p Plan[T]) Empty() bool { return p.Len() == 0 }

// Len returns the total number of changes in the plan.
func (p Plan[T]) Len() int { return len(p.Adds) + len(p.Updates) + len(p.Deletes) }

// Compute matches primary and replica items by key. Primary-only items are
// added, items on both sides that are not equal are updated, and replica-only
// items are deleted when prune is set. Only the first occurrence of a
// duplicate key is matched on either side; extra replica duplicates count as
// replica-only. Every slice in the result is sorted by key.
func Compute[T any](primary, replica []T, key func(T) string, equal func(a, b T) bool, prune bool) Plan[T] {
	want := make(map[string]T, len(primary))
	for _, p := range primary {
		k := key(p)
		if _, dup := want[k]; !dup {
			want[k] = p
		}
	}

	var plan Plan[T]
	matched := make(map[string]struct{}, len(replica))
	for _, r := range replica {
		k := key(r)
		p, inPrimary := want[k]
		if _, seen := matched[k]; inPrimary && !seen {
			matched[k] = struct{}{}
			if !equal(p, r) {
				plan.Updates = append(plan.Updates, Update[T]{Old: r, New: p})
			}
			continue
		}
		if prune {
			plan.Deletes = append(plan.Deletes, r)
		}
	}
	for k, p := range want {
		if _, ok := matched[k]; !ok {
			plan.Adds = append(plan.Adds, p)
		}
	}

	byKey := func(a, b T) int { return strings.Compare(key(a), key(b)) }
	slices.SortStableFunc(plan.Adds, byKey)
	slices.SortStableFunc(plan.Deletes, byKey)
	slices.SortStableFunc(plan.Updates, func(a, b Update[T]) int { return byKey(a.New, b.New) })
	return plan
}

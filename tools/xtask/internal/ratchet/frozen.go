// Package ratchet holds the forward-only ratchet gates: the tree may get better, never worse.
// Each gate is one `xtask ratchet <name>` subcommand with the same shape: collect (I/O), evaluate
// (pure), and return a report.Report.
package ratchet

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/aaldebs99/doppler/tools/xtask/internal/report"
)

// This file is the shared forward-only policy: measured values against a cap and a frozen
// baseline. Every ratchet here (lines, complexity, suppressions) reduces to one question: "for
// each thing measured, is its value within the cap, and if not, is it a known, frozen exception
// that has not grown?" Evaluate answers it once, purely, so each ratchet owns only its collection
// step and its wording.
//
// The only pass for a frozen entry is "over the cap and EXACTLY at its frozen value". Slack fails
// because an entry left at the old number is headroom the code can silently grow back into; stale
// fails because an entry that outlives its fix re-permits the next offender.

// MinReasonChars is the exclusive lower bound on the length of a frozen entry's reason, in
// characters after trimming.
const MinReasonChars = 20

// Frozen is one exception: a key (usually a repo-relative path), its frozen value, and why.
type Frozen struct {
	Key    string
	Value  int
	Reason string
}

// FindingKind is why a measurement or frozen entry fails the policy. Every kind is a failure;
// none is advisory.
type FindingKind int

const (
	// Offender is over the cap and not frozen.
	Offender FindingKind = iota
	// Regression is over the cap, frozen, and ABOVE its frozen value.
	Regression
	// Slack is over the cap, frozen, and BELOW its frozen value: lower the number.
	Slack
	// Stale is at or under the cap but still frozen: delete the entry.
	Stale
	// Unknown is a frozen key that matches nothing measured (renamed, deleted, not governed).
	Unknown
	// Duplicate is a key frozen more than once.
	Duplicate
	// Unjustified is a frozen entry whose reason is MinReasonChars characters or fewer.
	Unjustified
)

func (k FindingKind) String() string {
	switch k {
	case Offender:
		return "offender"
	case Regression:
		return "regression"
	case Slack:
		return "slack"
	case Stale:
		return "stale"
	case Unknown:
		return "unknown"
	case Duplicate:
		return "duplicate"
	case Unjustified:
		return "unjustified"
	}
	return fmt.Sprintf("FindingKind(%d)", int(k))
}

// Finding is one failure. Measured is zero for Unknown, Duplicate and Unjustified, which are about
// the exception list rather than a measurement; Frozen is zero for Offender, which has no entry.
type Finding struct {
	Key      string
	Kind     FindingKind
	Measured int
	Frozen   int
}

// Evaluate applies the ratchet policy. Pure.
//
// measured must cover EVERY scanned key, not only the ones over the cap: that is what tells Stale
// (frozen, present, compliant) apart from Unknown (frozen, absent). The cap is inclusive. Findings
// come back ordered by kind, worst first within offenders and regressions, then by key.
func Evaluate(limit int, measured map[string]int, frozen []Frozen) []Finding {
	var findings []Finding
	add := func(key string, kind FindingKind, value, frozenValue int) {
		findings = append(findings, Finding{Key: key, Kind: kind, Measured: value, Frozen: frozenValue})
	}
	table := make(map[string]int, len(frozen))
	for _, entry := range frozen {
		if utf8.RuneCountInString(strings.TrimSpace(entry.Reason)) <= MinReasonChars {
			add(entry.Key, Unjustified, 0, entry.Value)
		}
		if _, seen := table[entry.Key]; seen {
			add(entry.Key, Duplicate, 0, entry.Value)
		}
		table[entry.Key] = entry.Value
	}
	for key, value := range measured {
		frozenValue, isFrozen := table[key]
		if kind, failed := classify(value, frozenValue, isFrozen, limit); failed {
			add(key, kind, value, frozenValue)
		}
	}
	for key, value := range table {
		if _, present := measured[key]; !present {
			add(key, Unknown, 0, value)
		}
	}
	slices.SortStableFunc(findings, compareFindings)
	return findings
}

func classify(value, frozenValue int, isFrozen bool, limit int) (FindingKind, bool) {
	switch {
	case !isFrozen:
		return Offender, value > limit
	case value <= limit:
		return Stale, true
	case value > frozenValue:
		return Regression, true
	case value < frozenValue:
		return Slack, true
	default:
		return 0, false
	}
}

func compareFindings(a, b Finding) int {
	if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
		return c
	}
	if a.Kind == Offender || a.Kind == Regression {
		if c := cmp.Compare(b.Measured, a.Measured); c != 0 {
			return c
		}
	}
	return strings.Compare(a.Key, b.Key)
}

// wording is the per-ratchet text that turns findings into report sections.
type wording struct {
	// offenderHeading says what is measured, e.g. "Go file(s) over the 1000-line cap".
	offenderHeading string
	// unit is printed after values, e.g. "lines".
	unit string
	// list is the name of the variable holding the frozen entries, e.g. "Exceptions".
	list string
	// file is the repo-relative source file declaring that variable.
	file string
	// fix says how to fix a new offender without adding an exception.
	fix string
}

func (w wording) item(f Finding) string {
	switch f.Kind {
	case Offender, Stale:
		return fmt.Sprintf("%6d %s  %s", f.Measured, w.unit, f.Key)
	case Regression, Slack:
		return fmt.Sprintf("%6d %s  %s  (frozen at %d)", f.Measured, w.unit, f.Key, f.Frozen)
	case Unknown, Duplicate, Unjustified:
		return f.Key
	}
	return f.Key
}

// render pushes one section per kind present in findings onto rep.
func render(findings []Finding, w wording, rep *report.Report) {
	items := make(map[FindingKind][]string)
	for _, f := range findings {
		items[f.Kind] = append(items[f.Kind], w.item(f))
	}
	rep.Push(w.offenderHeading, items[Offender], fmt.Sprintf(
		"%s\nOnly if an exception is genuinely right: add {Key, Value, Reason} to %s in %s with "+
			"the exact current value and a reason longer than %d characters.",
		w.fix, w.list, w.file, MinReasonChars))
	rep.Push("frozen entr(y/ies) grew past the frozen number (regression)", items[Regression],
		fmt.Sprintf("Bring each back down to at most its frozen number. Do not raise the number in "+
			"%s: the ratchet only moves toward the cap.\n%s", w.list, w.fix))
	rep.Push("frozen entr(y/ies) improved but the frozen number was not lowered (slack)",
		items[Slack], fmt.Sprintf("Nice work. Now lock it in: in %s, update the frozen number in "+
			"%s to the new value shown above, in the same commit. Otherwise the code can grow back "+
			"into the headroom with this gate printing clean.", w.file, w.list))
	rep.Push("frozen entr(y/ies) now within the cap (stale)", items[Stale], fmt.Sprintf(
		"Delete these entries from %s in %s. An exception that outlives its fix silently "+
			"re-permits the next offender at that key.", w.list, w.file))
	rep.Push("frozen entr(y/ies) match nothing that was measured (unknown)", items[Unknown],
		fmt.Sprintf("The key was renamed, deleted, or is not governed by this ratchet. Delete or "+
			"repoint the entry in %s (%s); as written it protects nothing.", w.list, w.file))
	rep.Push("key(s) frozen more than once", items[Duplicate],
		fmt.Sprintf("Keep exactly one entry per key in %s (%s).", w.list, w.file))
	rep.Push("frozen entr(y/ies) without a real reason", items[Unjustified], fmt.Sprintf(
		"Every entry in %s (%s) needs a reason longer than %d characters saying why the "+
			"exception is right and what would remove it.", w.list, w.file, MinReasonChars))
}

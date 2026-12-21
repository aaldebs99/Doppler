package syncer

import (
	"context"
	"fmt"

	"github.com/aaldebs99/doppler/internal/diff"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// listWriter turns one list kind's plan into writes: domains, adlists or clients.
type listWriter[T any] struct {
	kind Kind
	// name names an item in logs and errors.
	name func(T) string
	// gravity says which updates take effect only once gravity is rebuilt. It is nil for a kind
	// gravity does not read; for the one it reads (adlists), every add needs gravity too.
	gravity func(u diff.Update[T]) bool
	add     func(ctx context.Context, r *replicaRun, item T) error
	update  func(ctx context.Context, r *replicaRun, u diff.Update[T]) error
	del     func(ctx context.Context, r *replicaRun, item T) error
}

// upserts are the plan's adds, then its updates. An update is named after the replica's entry,
// which is the one it changes.
func (lw listWriter[T]) upserts(p diff.Plan[T]) []write {
	ws := make([]write, 0, len(p.Adds)+len(p.Updates))
	for _, item := range p.Adds {
		ws = append(ws, write{
			kind: lw.kind, verb: verbAdd, item: lw.name(item), gravity: lw.gravity != nil,
			send: func(ctx context.Context, r *replicaRun) error { return lw.add(ctx, r, item) },
		})
	}
	for _, u := range p.Updates {
		ws = append(ws, write{
			kind: lw.kind, verb: verbUpdate, item: lw.name(u.Old), gravity: lw.gravity != nil && lw.gravity(u),
			send: func(ctx context.Context, r *replicaRun) error { return lw.update(ctx, r, u) },
		})
	}
	return ws
}

// enablesAdList says whether an adlist update enables a disabled list, the one update that needs
// gravity. FTL answers through its vw_gravity view, which applies each list's enabled flag and
// groups at query time, so a comment, group or disable change is live once FTL reloads its lists,
// and a deleted list takes its own gravity rows with it. A disabled list has no domains in
// gravity, though, so enabling it, like adding a list, waits for gravity to download them.
func enablesAdList(u diff.Update[AdListItem]) bool { return !u.Old.Enabled && u.New.Enabled }

// deletes are the plan's deletes, of the replica's entries as the replica spells them.
func (lw listWriter[T]) deletes(items []T) []write {
	ws := make([]write, 0, len(items))
	for _, item := range items {
		ws = append(ws, write{kind: lw.kind, verb: verbDelete, item: lw.name(item), send: func(ctx context.Context, r *replicaRun) error {
			return lw.del(ctx, r, item)
		}})
	}
	return ws
}

var (
	domainWrites = listWriter[DomainItem]{
		kind: KindDomains, name: domainName,
		add: func(ctx context.Context, r *replicaRun, d DomainItem) error {
			in, err := r.domainInput(d)
			if err != nil {
				return err
			}
			return r.c.AddDomain(ctx, in)
		},
		update: func(ctx context.Context, r *replicaRun, u diff.Update[DomainItem]) error {
			in, err := r.domainInput(u.New)
			if err != nil {
				return err
			}
			return r.c.UpdateDomain(ctx, in)
		},
		del: func(ctx context.Context, r *replicaRun, d DomainItem) error {
			return r.c.DeleteDomain(ctx, d.Type, d.Kind, d.Domain)
		},
	}
	adListWrites = listWriter[AdListItem]{
		kind: KindAdLists, name: adListName, gravity: enablesAdList,
		add: func(ctx context.Context, r *replicaRun, a AdListItem) error {
			in, err := r.adListInput(a)
			if err != nil {
				return err
			}
			return r.c.AddAdList(ctx, in)
		},
		update: func(ctx context.Context, r *replicaRun, u diff.Update[AdListItem]) error {
			in, err := r.adListInput(u.New)
			if err != nil {
				return err
			}
			return r.c.UpdateAdList(ctx, in)
		},
		del: func(ctx context.Context, r *replicaRun, a AdListItem) error {
			return r.c.DeleteAdList(ctx, a.Type, a.Address)
		},
	}
	clientWrites = listWriter[ClientItem]{
		kind: KindClients, name: clientName,
		add: func(ctx context.Context, r *replicaRun, c ClientItem) error {
			in, err := r.clientInput(c)
			if err != nil {
				return err
			}
			return r.c.AddClient(ctx, in)
		},
		update: func(ctx context.Context, r *replicaRun, u diff.Update[ClientItem]) error {
			in, err := r.clientInput(u.New)
			if err != nil {
				return err
			}
			// The replica's entry may spell the identifier in another case; it is addressed as the
			// replica has it.
			in.Client = u.Old.Client
			return r.c.UpdateClient(ctx, in)
		},
		del: func(ctx context.Context, r *replicaRun, c ClientItem) error {
			return r.c.DeleteClient(ctx, c.Client)
		},
	}
)

// replicaGroupIDs turns group names into the replica's group IDs. A name the replica has no group
// for fails the write that needs it.
func (r *replicaRun) replicaGroupIDs(names []string) ([]int, error) {
	ids := make([]int, 0, len(names))
	for _, name := range names {
		id, ok := r.groupIDs[name]
		if !ok {
			return nil, fmt.Errorf("group %q does not exist on the replica", name)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// domainInput is d with its group names turned into the replica's group IDs.
func (r *replicaRun) domainInput(d DomainItem) (pihole.DomainInput, error) {
	ids, err := r.replicaGroupIDs(d.Groups)
	if err != nil {
		return pihole.DomainInput{}, err
	}
	return pihole.DomainInput{Domain: d.Domain, Type: d.Type, Kind: d.Kind, Comment: d.Comment, Groups: ids, Enabled: d.Enabled}, nil
}

// adListInput is a with its group names turned into the replica's group IDs.
func (r *replicaRun) adListInput(a AdListItem) (pihole.AdListInput, error) {
	ids, err := r.replicaGroupIDs(a.Groups)
	if err != nil {
		return pihole.AdListInput{}, err
	}
	return pihole.AdListInput{Address: a.Address, Type: a.Type, Comment: a.Comment, Groups: ids, Enabled: a.Enabled}, nil
}

// clientInput is c with its group names turned into the replica's group IDs.
func (r *replicaRun) clientInput(c ClientItem) (pihole.ClientInput, error) {
	ids, err := r.replicaGroupIDs(c.Groups)
	if err != nil {
		return pihole.ClientInput{}, err
	}
	return pihole.ClientInput{Client: c.Client, Comment: c.Comment, Groups: ids}, nil
}

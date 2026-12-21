package syncer

import (
	"context"
	"time"

	"github.com/aaldebs99/doppler/internal/config"
	"github.com/aaldebs99/doppler/internal/pihole"
)

// Client is the part of the Pi-hole API a sync uses. *pihole.Client satisfies it; tests use a
// recording fake.
type Client interface {
	Login(ctx context.Context) error
	Logout(ctx context.Context) error
	Version(ctx context.Context) (pihole.Version, error)
	FTLUptime(ctx context.Context) (time.Duration, error)

	Groups(ctx context.Context) ([]pihole.Group, error)
	AddGroup(ctx context.Context, g pihole.GroupInput) error
	UpdateGroup(ctx context.Context, name string, g pihole.GroupInput) error
	DeleteGroup(ctx context.Context, name string) error

	Domains(ctx context.Context) ([]pihole.Domain, error)
	AddDomain(ctx context.Context, d pihole.DomainInput) error
	UpdateDomain(ctx context.Context, d pihole.DomainInput) error
	DeleteDomain(ctx context.Context, t pihole.ListType, k pihole.MatchKind, domain string) error

	ConfigArray(ctx context.Context, p pihole.ConfigPath) (pihole.ConfigArray, error)
	ConfigReadOnly(ctx context.Context) (bool, error)
	AddConfigItem(ctx context.Context, p pihole.ConfigPath, item string, restart bool) error
	DeleteConfigItem(ctx context.Context, p pihole.ConfigPath, item string, restart bool) error

	AdLists(ctx context.Context) ([]pihole.AdList, error)
	AddAdList(ctx context.Context, a pihole.AdListInput) error
	UpdateAdList(ctx context.Context, a pihole.AdListInput) error
	DeleteAdList(ctx context.Context, t pihole.AdListType, address string) error

	Clients(ctx context.Context) ([]pihole.ClientEntry, error)
	AddClient(ctx context.Context, c pihole.ClientInput) error
	UpdateClient(ctx context.Context, c pihole.ClientInput) error
	DeleteClient(ctx context.Context, client string) error

	RestartDNS(ctx context.Context) error
	RunGravity(ctx context.Context) error
}

// ClientFactory builds the client for one configured Pi-hole. It is called once per instance per
// run, the primary first, and never for a replica once the primary has failed.
type ClientFactory func(inst config.Instance) (Client, error)

// The real client must keep satisfying the interface.
var _ Client = (*pihole.Client)(nil)

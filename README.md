<p align="center">
  <img src="assets/doppler.svg" alt="Doppler logo" width="160">
</p>

<h1 align="center">Doppler</h1>

Doppler keeps two or more [Pi-holes](https://pi-hole.net/) in sync. Pick one as your **primary**
and Doppler copies your changes to the others, the **replicas**. Add a site to the allowlist on
the primary and your phone gets the same answer whichever Pi-hole it asks.

It's a lightweight alternative to [nebula-sync](https://github.com/lovelaze/nebula-sync) for
Pi-hole v6. Instead of importing a backup on every run, Doppler compares the entries on each
Pi-hole and only writes what changed. **If they already match, there's nothing to write and no
DNS restart.** Only CNAME changes need a restart, and you can leave that to your next maintenance
window.

## What it does

- **Domains and adlists:** sync exact and regex allow and deny rules, and the lists Pi-hole
  downloads, along with their comments, groups and enabled state.
- **Groups and clients:** assign a device to a group once and the same rules apply on every
  replica, even when Pi-hole gave the group a different ID on each one.
- **Local DNS:** give your server a name and point aliases at it with host and CNAME records.
- **Dry runs:** see what Doppler would add, change or delete on each replica before it writes
  anything.
- **Scheduling and monitoring:** run once, on an interval or with cron. Check the last run over
  HTTP or have Doppler send the result to a webhook.

You choose which entries to sync. DHCP leases, query history and other Pi-hole settings stay
local. [Moving from nebula-sync?](#migrating-from-nebula-sync)

## Quickstart

You need a primary with the Pi-hole v6 API and at least one replica running **FTL v6.3 or newer**.
FTL is Pi-hole's DNS engine. Run one copy of Doppler anywhere that can reach all of them.

### Run it with Docker Compose

In a new folder, create a `secrets` directory. Save each Pi-hole's password in a separate text
file, `secrets/primary-password` and `secrets/replica-password`. Keep these files out of Git and
make sure the container's user (UID 65532) can read them.

Save this as `doppler.yaml`, replacing the two URLs. Use the address each Pi-hole answers on
**without** `/admin` or `/api`. Doppler adds `/api` itself and won't follow redirects.

```yaml
primary:
  url: https://dns1.example.com
  passwordFile: /run/secrets/doppler/primary-password
replicas:
  - url: https://dns2.example.com
    passwordFile: /run/secrets/doppler/replica-password

schedule:
  interval: 10m

dryRun: true # Preview changes first.
prune:
  enabled: false # Keep entries that exist only on the replica.
sync:
  cnames:
    onChange: defer # Save aliases without restarting DNS.
```

Save this as `compose.yaml` beside it:

```yaml
services:
  doppler:
    image: ghcr.io/aaldebs99/doppler:latest
    restart: unless-stopped
    stop_grace_period: 2m
    volumes:
      - ./doppler.yaml:/etc/doppler/doppler.yaml:ro
      - ./secrets:/run/secrets/doppler:ro
    ports:
      - "127.0.0.1:8080:8080"
```

Check the configuration, then preview the first sync:

```sh
docker compose run --rm doppler validate
docker compose run --rm doppler run
```

`validate` prints the settings with secrets hidden, without contacting either Pi-hole. `run`
contacts both. With `dryRun: true` it logs each `planned write` or says `no changes`.

**Before you turn off dry run**, check that the primary is the Pi-hole you want to copy **from**.
The example keeps replica-only entries and leaves CNAME changes waiting for the next FTL restart.
Doppler's [defaults](#configuration) are different: it removes replica-only entries and restarts
FTL when CNAMEs change. If you want those defaults, remove the `prune` and `sync` blocks and
preview again, paying particular attention to `op=delete`.

When the changes look right, set `dryRun: false` in `doppler.yaml` and start Doppler:

```sh
docker compose up -d
docker compose logs -f doppler
```

It syncs straight away, then waits ten minutes after each run before starting the next. Open
[the status report](http://127.0.0.1:8080/status) on the Docker host to see how it went.
If nothing else changed, the next run should say `no changes`.

To pick up edits to your settings or passwords, run `docker compose up -d --force-recreate`.
To update the image, run `docker compose pull && docker compose up -d`.

### Run it without Docker

Download a binary for Linux or macOS (amd64 or arm64) from
[GitHub Releases](https://github.com/aaldebs99/Doppler/releases). Each release includes
`checksums.txt` for checking the archives with `sha256sum -c --ignore-missing checksums.txt`.
Or install with Go:

```sh
go install github.com/aaldebs99/doppler/cmd/doppler@latest
```

Use the same `doppler.yaml`, changing the two `passwordFile` paths to point at the files on your
machine. For a one-off preview, even if the file has `dryRun: false`:

```sh
doppler validate --config doppler.yaml
DOPPLER_DRY_RUN=true doppler run --config doppler.yaml
```

| Command            | What it does                                                                                               |
| ------------------ | ---------------------------------------------------------------------------------------------------------- |
| `doppler validate` | Check the configuration and print it with secrets redacted.                                                |
| `doppler run`      | Sync once and exit. No schedule needed.                                                                    |
| `doppler serve`    | Sync on startup and on a schedule, and serve `/healthz` and `/status`. The container runs this by default. |
| `doppler version`  | Print the version and exit.                                                                                |

`--config` works before or after the command. `run` exits with `0` on success, `1` if the sync
failed and `2` for a bad configuration or command line.

### Run it on Kubernetes

[The Kubernetes example](deploy/kubernetes/) includes a Flux `HelmRelease` for the bjw-s
app-template chart, a ConfigMap and a Secret template. Use a separate URL for each Pi-hole so a
load balancer can't send two requests for the same replica to different servers.

The example runs Doppler as a non-root user with a read-only root filesystem. The image has no
shell, so use an HTTP probe on `/healthz`. On `SIGTERM` or `SIGINT`, Doppler finishes the current
sync and its webhook. Allow enough time for that before forcing a shutdown, especially if you
enable gravity rebuilds.

## Configuration

[**`config/doppler.example.yaml`**](config/doppler.example.yaml) documents every setting, its
default and the matching environment variable. For each additional Pi-hole, add a `- url:` entry
under `replicas` with its own password or password file.

Doppler looks for `--config PATH`, then `DOPPLER_CONFIG`, then `/etc/doppler/doppler.yaml`.
You can also skip the file and configure everything through the environment. Variables override
YAML. Use `DOPPLER_` followed by the setting in `UPPER_SNAKE_CASE`, numbering replicas from zero.
For example, `DOPPLER_REPLICAS_0_URL` changes the first replica's address and
`DOPPLER_SYNC_DNS_HOSTS=false` leaves local host records alone.

| Setting                                | Default     | When to change it                                                                                            |
| -------------------------------------- | ----------- | ------------------------------------------------------------------------------------------------------------ |
| `schedule.interval` or `schedule.cron` | Neither set | `serve` needs one. Use `10m` to wait between runs or `"0 3 * * *"` for 3 am in the process time zone (`TZ`). |
| `dryRun`                               | `false`     | Set to `true` to preview writes without changing Pi-hole.                                                    |
| `prune.enabled`                        | `true`      | Set to `false` if replicas have entries of their own.                                                        |
| `sync.cnames.onChange`                 | `restart`   | Set to `defer` if Doppler must never restart FTL.                                                            |
| `sync.adlists.gravity`                 | `never`     | Set to `onChange` to fetch new or re-enabled adlists without waiting for Pi-hole's next gravity run.         |

All six sync switches are on by default: `sync.domains`, `sync.groups`, `sync.clients`,
`sync.adlists.enabled`, `sync.dnsHosts` and `sync.cnames.enabled`.

**Passwords and webhook URLs** can come from files, the environment or YAML. Use `password` or
`passwordFile`, not both. An environment override replaces either one in the file. Doppler trims
trailing newlines from secret files and rejects empty ones. It doesn't expand `${VAR}` inside
YAML or accept credentials in Pi-hole URLs. Unknown settings stop startup, apart from Kubernetes
service link variables such as `DOPPLER_SERVICE_HOST`.

### What happens to entries I added on a replica?

Sync is one-way. If you edit a shared rule on the replica, the next sync puts the primary's
version back. **Pruning** also deletes entries the primary doesn't have. If you use
pihole-updatelists on a replica, for instance, put its `ADLISTS_URL` and `WHITELIST_URL` entries
on the primary too, or turn pruning off. To manage a whole category locally, switch off its sync
instead.

With pruning on, Doppler protects you if a whole category disappears. For example, if the primary
has no clients but the replica has ten, Doppler keeps all ten and reports a failed run, even in a
dry run. Other categories can still sync. Only set `prune.allowEmptyPrimary: true` if you meant
to empty those categories on every replica.

Doppler never deletes the `Default` group or a group a remaining domain, adlist or client still
uses. With `sync.groups: false`, it matches memberships by name against existing groups, keeps
memberships in replica-only groups and warns about missing groups.

### When do DNS changes take effect?

**Domains, groups, clients and local host records** take effect without restarting FTL.

**CNAMEs** are aliases. Pi-hole saves them right away but only uses them after FTL restarts.
With `restart`, Doppler batches the changes into one restart per affected replica. With `defer`,
it logs how many changes are waiting and leaves the restart to you.

**Adlists** are addresses of lists, not the domains inside them. Pi-hole downloads the domains
when it rebuilds its database, called gravity. New or re-enabled lists normally wait for the
replica's next gravity run. Run `pihole -g` on that replica to fetch them now, or set
`sync.adlists.gravity: onChange` to have Doppler do it for you. Disabling or deleting a list,
editing a comment or changing groups needs no rebuild. Gravity doesn't restart FTL.

## Checking a sync

`serve` listens on `:8080` by default. The Compose example keeps that port local to the Docker
host. The endpoints don't require a password.

- **`GET /status`** returns JSON. Check `report.failed` first, then `report.replicas` for each
  replica's counts, warnings, errors, skipped categories and protected groups. `restarted`,
  `restartPending` and `gravityRan` tell you what happened on that replica. `report` is `null`
  until the first run finishes.
- **`GET /healthz`** checks the scheduler, not whether the last sync succeeded. It returns `200`
  while the scheduler is running and `503` if it falls behind, allowing time for retries and
  gravity runs.

For notifications, set `webhooks.successFile` and `webhooks.failureFile` to files containing
your webhook URLs, for example the success and `/fail` URLs from [Healthchecks](https://healthchecks.io/).
Doppler POSTs the run report as JSON, including for dry runs. A delivery failure is logged but
doesn't turn a successful sync into a failure.

### Troubleshooting

| What you see                   | What to check                                                                                                                                                                                   |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| A redirect when connecting     | Give Doppler the final URL, including `https://` if needed. It won't forward credentials to a redirect.                                                                                         |
| Hosts or CNAMEs skipped        | Check `misc.readOnly` and any `FTLCONF_*` variable setting `dns.hosts` or `dns.cnameRecords`. Writing these with an application password requires `webserver.api.app_sudo=true` on the replica. |
| CNAMEs saved but not resolving | With `defer`, restart FTL when ready. If a restart failed or Doppler was killed during a sync, restart FTL on that replica to apply saved changes.                                              |
| A new list isn't taking effect | Check `gravityRan` and the warnings. If a rebuild failed, was skipped or missed the new list, run `pihole -g` on that replica.                                                                  |

## Migrating from nebula-sync

Start with a dry run and compare the changes before switching over. Stop nebula-sync before you
let Doppler write to the same replicas.

| nebula-sync                                              | Doppler                                                                                    |
| -------------------------------------------------------- | ------------------------------------------------------------------------------------------ |
| `PRIMARY`, `REPLICAS`                                    | `primary` and `replicas`, with a separate `url` and `password` or `passwordFile` for each  |
| `CRON`, `TZ`                                             | `schedule.cron` and `TZ`, or use `schedule.interval`                                       |
| `SYNC_GRAVITY_DOMAIN_LIST`, `SYNC_GRAVITY_GROUP`         | `sync.domains`, `sync.groups`                                                              |
| `SYNC_GRAVITY_AD_LIST`, `SYNC_GRAVITY_CLIENT`            | `sync.adlists.enabled`, `sync.clients`                                                     |
| `*_BY_GROUP`                                             | Group memberships travel with the domains, adlists and clients.                            |
| `SYNC_CONFIG_DNS=false`                                  | Set **both** `sync.dnsHosts` and `sync.cnames.enabled` to `false`.                         |
| `RUN_GRAVITY`                                            | `sync.adlists.gravity: never` matches `false`. Use `onChange` for new or re-enabled lists. |
| `CLIENT_SKIP_TLS_VERIFICATION`, `CLIENT_TIMEOUT_SECONDS` | `http.tlsSkipVerify`, `http.timeout` (a duration like `10s`)                               |
| `CLIENT_RETRY_DELAY_SECONDS`                             | `http.retries` sets the retry count. The delay increases after each attempt.               |
| `WEBHOOK_SYNC_SUCCESS_URL`, `WEBHOOK_SYNC_FAILURE_URL`   | `webhooks.success`, `webhooks.failure` (JSON POST only)                                    |

There's no equivalent to `FULL_SYNC=true`. Doppler doesn't copy DHCP leases or the DHCP, NTP,
resolver, database, misc or debug settings. Configure those settings on each replica, for
example with Pi-hole's `FTLCONF_*` environment variables.

## Under the hood

Doppler is a single Go binary. It reads the primary through Pi-hole's REST API, compares entries
in memory and sends individual adds, updates and deletes. If it can't read the primary in full,
it leaves every replica alone. It works on up to four replicas at once and logs out after each
sync to free the API sessions.

Adlists match by type and exact address. Clients match by IP address, CIDR range, MAC address,
hostname or interface, ignoring case. The replica keeps its own spelling.

<details>
<summary>How Doppler handles restarts and gravity rebuilds</summary>

Replicas take turns restarting FTL or rebuilding gravity. After a restart Doppler waits up to
60 seconds for the API to answer again. If it doesn't, Doppler warns, skips gravity there and
moves on.

Only the last CNAME write requests a restart. If that write fails after others succeeded, or
Pi-hole may have saved a change without replying, Doppler tries `restartdns` once. This fallback
requires `webserver.api.allow_destructive`. If it fails, `serve` remembers the pending restart
and checks FTL's uptime before retrying next time. That memory doesn't survive a process restart
or carry over between `run` commands.

With `onChange`, Doppler also requests gravity if it can't tell whether Pi-hole saved a new or
re-enabled list. It allows 15 minutes per replica. An expired session gets one fresh login, but
Doppler never repeats a rebuild that started. A rebuild already in progress is a warning, not a
failure.

</details>

## Development

You need [mise](https://mise.jdx.dev/) for the tools and Docker for the image and Pi-hole tests.

```sh
mise trust && mise install
mise run test:go  # Unit tests with the race detector
mise run test:e2e # Sync between disposable Pi-hole containers
mise run ci       # All the checks GitHub runs
```

[CLAUDE.md](CLAUDE.md) covers the layout and conventions. The [mise tasks](.mise/config.toml)
include the [ratchets](docs/ratchets.md) and the [Renovate](.renovaterc.json5) config check.

## CI and releases

Pull requests build the Linux amd64 and arm64 images without publishing them. A push to `main`
that passes CI publishes `ghcr.io/aaldebs99/doppler:main` for trying unreleased changes.
`doppler version` identifies the commit.

Merging the [release-please](release-please-config.json) PR tags `vX.Y.Z` and publishes the
binaries and images. Image tags have no leading `v`: use `X.Y.Z` to pin a release, `X.Y` to
follow its patches or `latest` for the newest release. See the [changelog](CHANGELOG.md).

## License

Doppler is licensed under the [MIT License](LICENSE).

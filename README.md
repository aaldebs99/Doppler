# Doppler

Doppler keeps Pi-hole v6 replicas in step with a primary without restarting FTL.

Tools like nebula-sync copy whole configuration blobs through Teleporter, and every import restarts FTL on every replica, which drops DNS for a moment and re-imports the query history. Doppler works the other way. It reads both sides over the REST API, compares them in memory, and sends only the individual additions, updates and deletions that are needed. A run with nothing to change makes no writes at all.

## What it syncs

Doppler syncs allow and deny domains (exact and regex, with their comment, enabled flag and groups), groups (matched by name), adlists, clients, local DNS host records (`dns.hosts`) and CNAME records (`dns.cnameRecords`) from one primary to any number of replicas. An adlist is matched by its type (allow or block) and exact address, and synced with its comment, enabled flag and groups. A client is matched by its identifier (an IP address, CIDR range, MAC address, hostname or interface; the match ignores case and the replica keeps its own spelling) and synced with its comment and groups. It does not sync DHCP or any other configuration. Each of the six kinds can be switched off.

Writing adlists or clients never restarts FTL: Pi-hole reloads its lists itself. Only a new adlist, or a disabled one enabled again, needs gravity rebuilt on the replica before it blocks, because gravity is what downloads a list's domains. Every other adlist change is live immediately: FTL applies each list's enabled flag and groups when it answers a query, so a comment, group or disable change takes effect as soon as it reloads its lists, and a deleted adlist takes its domains with it. `sync.adlists.gravity` controls the rebuild.

With `never` (the default), new and re-enabled adlists take effect at the replica's next gravity run (its own schedule, or `pihole -g`), and Doppler warns `<n> adlist changes take effect at the next gravity run on <url>` when it added or re-enabled any. It says nothing when such a write's outcome was unknown (a timeout or a lost answer). With `onChange`, Doppler runs gravity once on each replica where it added or re-enabled an adlist in that run, or where such a write's outcome was unknown, since it may have been saved. Replicas take turns (gravity shares the lock that serialises FTL restarts), and Doppler waits up to 15 minutes for each run and never repeats one that started. If the session has expired by the time it asks, so that gravity never started, it logs in again once and asks once more. Gravity is heavy, since it downloads and rebuilds every list, but it does not restart FTL. If gravity is already running on the replica, that is a warning, not a failure: `gravity already running on <url>; changes it did not include are re-applied on the next sync`, because that run may have read the adlists before Doppler wrote them. If the replica's API did not come back after an FTL restart earlier in the run, Doppler skips gravity there with a warning. A failed gravity run fails the sync and says to run `pihole -g` on the replica. A dry run only logs `planned gravity`.

If a replica loads its own adlists, for example with pihole-updatelists and `ADLISTS_URL`, prune deletes them unless the primary has them too. Add them to the primary, or set `prune.enabled: false`.

## Quick start

Write a configuration file (start from [`config/doppler.example.yaml`](config/doppler.example.yaml)), then run the container:

```sh
docker run -d --name doppler -p 8080:8080 \
  -v ./doppler.yaml:/etc/doppler/doppler.yaml:ro \
  -v ./secrets:/run/secrets/doppler:ro \
  ghcr.io/aaldebs99/doppler:<version>
```

The image runs `doppler serve` by default. Releases are tagged `X.Y.Z`, `X.Y` and `latest`, and `main` is the newest commit on main that passed CI, for trying unreleased changes (`doppler version` names its commit). You can also install with Go, or download a release archive (linux and darwin, amd64 and arm64, with a `checksums.txt` you can check with `sha256sum -c --ignore-missing checksums.txt`) from the GitHub releases page:

```sh
go install github.com/aaldebs99/doppler/cmd/doppler@latest
```

The commands are `version`, `validate` (check the configuration and print it with secrets redacted; it does not contact the Pi-holes), `run` (sync once and exit) and `serve` (sync on a schedule and serve `/healthz` and `/status`). `--config PATH` goes before or after the command. On `SIGTERM` or `SIGINT`, both `run` and `serve` finish the sync in progress (and its webhook) before exiting, because a half-synced replica is worse than a slow shutdown; your orchestrator's grace period bounds the wait. The configuration file is the `--config` path, else `$DOPPLER_CONFIG`, else `/etc/doppler/doppler.yaml` if it exists; with none of them the configuration comes from the environment alone. Exit codes are 0 for success, 1 when a sync failed and 2 for a usage or configuration error. Try a new setup with `dryRun: true`, which logs the planned operations and writes nothing.

## The no-restart guarantee, and its limits

Domains, groups, adlists, clients and host records never restart FTL. A domain write makes FTL reload its lists, and host records are re-read by dnsmasq's hosts directory watcher. Doppler needs no gravity run for domains or host records; adlists are the one case where a gravity run is useful, and only for a new or re-enabled list (see above).

CNAME records are the exception, because FTL only applies them on restart. With `sync.cnames.onChange: restart` (the default), a run that changes CNAMEs restarts FTL on that replica exactly once: the last CNAME write carries `restart=true`, and if the final CNAME write fails or its outcome is unknown (a timeout or a lost answer, which may still have saved it), Doppler falls back to one `POST /api/action/restartdns`, which it never retries. A run with no changes never restarts anything. With `onChange: defer`, Doppler never restarts FTL. It logs `N CNAME changes pending FTL restart`, and the changes go live at the next restart of FTL, whenever that happens.

Restarts happen one replica at a time, so replicas behind one Service never re-import their history together. A replica that may restart FTL (its CNAME writes, the `restartdns` fallback, or the retry of a missed restart) waits for the replicas before it, and after a restart Doppler waits until that replica's API answers again from the restarted FTL before it moves on to the next replica or logs out. If the API is not back within 60 seconds, Doppler logs a warning (`<url> did not come back within 60s after the FTL restart`) and carries on; that is not a failure. Other kinds still sync on all replicas in parallel.

If a restart cannot be made, the run fails and Doppler remembers that the replica has saved but not live CNAMEs. On its next run it reads FTL's uptime: if FTL has restarted since, it clears the flag, otherwise it retries `restartdns`. This memory lives in the running process, so it survives between scheduled runs in `serve` but not across separate `run` invocations. There is also a gap you should know about: if Doppler is killed between two CNAME writes, the CNAMEs already saved but not yet live are invisible to later diffs, because FTL already reports them as present. Restart FTL on that replica by hand to apply them.

When a restart happens it is cheap if FTL has little to do at startup. Setting `FTLCONF_database_DBimport=false` on the replicas (or lowering `webserver.api.maxHistory`) makes FTL skip re-importing query history, so any FTL restart, not only Doppler's, becomes quick.

## Requirements

Replicas need Pi-hole v6 with FTL v6.3 or newer, which introduced the `?restart=` parameter Doppler relies on; older replicas fail the run. The primary only needs the v6 API.

Doppler never follows HTTP redirects, because following one would send the password and the session to wherever it points. If an instance answers with a redirect (say from `http://` to `https://`, or to a path behind a reverse proxy), the run fails with an error naming the location it pointed to: set the instance URL to that final location.

Application passwords work for reading. Writing configuration (host and CNAME records) with an application password needs `webserver.api.app_sudo=true` on the replica; without it Doppler warns and skips those kinds. The `restartdns` fallback needs `webserver.api.allow_destructive`. Doppler always logs out (`DELETE /api/auth`) when it is done, because Pi-hole limits the number of API sessions.

If `dns.hosts` or `dns.cnameRecords` is pinned on a replica through an `FTLCONF_*` environment variable, or the replica has `misc.readOnly` set, Doppler skips that kind on that replica with a warning. That is not a failure.

## Configuration

Configuration is one YAML file plus environment overrides, applied in this order: built-in defaults, the file, `DOPPLER_*` variables, then the `*File` secrets. Unknown keys in the file and unknown `DOPPLER_*` variables are errors. The variable name is `DOPPLER_` plus the key path in upper snake case; replicas are numbered, so `replicas[1].url` is `DOPPLER_REPLICAS_1_URL`. Booleans accept the usual `true` and `false`, durations are Go durations such as `10s` or `1h`. `DOPPLER_CONFIG` names the file. The variables Kubernetes service links create for any Service whose name starts with `doppler` (such as `DOPPLER_SERVICE_HOST`, `DOPPLER_PORT_8080_TCP_ADDR` or, for a Service `doppler-health`, `DOPPLER_HEALTH_SERVICE_HOST` and `DOPPLER_HEALTH_PORT`) are ignored, unless the name is also a real key, which always wins.

[`config/doppler.example.yaml`](config/doppler.example.yaml) is the complete reference: every key, with its environment variable and default, documented where you set it. A test keeps it in step with the code, so a key cannot exist without being documented there.

### Secrets

Passwords and webhook URLs (which usually embed a token) can be given inline, from the environment, or, preferably, as files with the `*File` keys. File contents have trailing newlines trimmed, and a file that is empty or holds only whitespace is an error rather than an empty secret (an empty password would mean no authentication, and an empty webhook URL would silently turn its alerts off). A value and its `*File` twin are mutually exclusive when both come from the file or both from the environment; when the environment sets one of them, it replaces the file's value for the pair, so `DOPPLER_PRIMARY_PASSWORD_FILE` overrides a `primary.password` in the file. Doppler never prints a secret: `validate` and the logs show `[redacted]`. This suits Docker and Kubernetes secrets mounted as files.

Instance URLs must not carry credentials (`http://user:pass@host`): Doppler would not use them, so they are rejected. Use `password` or `passwordFile`.

## Prune and the empty-primary guard

With `prune.enabled` (the default), anything on a replica that the primary lacks is deleted, so the primary is the source of truth. As a safety net, if the primary has none of a kind while a replica has some, Doppler refuses to prune that kind. It fails the run (so the failure webhook fires) with a message telling you to set `prune.allowEmptyPrimary: true` if emptying the replica is intended. A dry run still fails when the guard trips.

## Groups

Groups are matched by name, because numeric IDs differ between instances. The `Default` group is never deleted. Prune never deletes a replica group that something staying on the replica still uses; such groups are logged as kept. What stays is judged after the run's own changes: with a kind synced and prune on, replica-only adlists, clients or domains of that kind are pruned, so they no longer protect their groups, while entries of a kind that is switched off are the replica's own and still do. A group deleted on the primary therefore goes from the replicas in the same run that unlinks or removes its adlists, clients and domains. With `sync.groups: false`, the replica's groups are its own: a synced domain's, adlist's or client's membership is the primary's, mapped by name onto groups that already exist on the replica (a primary group the replica lacks is left out, with a warning), plus its memberships on the replica in groups the primary does not have, which Doppler leaves alone.

## Health, status and webhooks

`serve` listens on `health.listen` (default `:8080`). `GET /healthz` answers 200 while the scheduler is alive, including before the first run has finished, and 503 when it has gone stale: when the last finished run started more than twice the schedule's period ago, plus a slack for a request retried to the end. A run only counts once it ends, so under `sync.adlists.gravity: onChange` the slack also allows a full gravity run (up to 15 minutes) on every replica, because the replicas take turns. `GET /status` returns JSON with the last tick, the period and the last run report: per replica, the counts added, updated and deleted per kind, kept groups, guarded and skipped kinds, warnings, errors, whether FTL restarted or a restart is pending (`restarted`, `restartPending`), and whether gravity ran (`gravityRan`).

If `webhooks.success` or `webhooks.failure` is set, Doppler POSTs that same JSON report (with `User-Agent: doppler`) after a run. The URLs work with healthchecks.io, whose success and `/fail` endpoints accept a POST. Delivery errors are only logged and never fail a run.

## Kubernetes

[`deploy/kubernetes`](deploy/kubernetes) has an example Flux `HelmRelease` for the bjw-s app-template chart, with a ConfigMap and a Secret stub. Set `enableServiceLinks: false`, although Doppler ignores the variables that service links would add for its own Service and any other whose name starts with `doppler`. The image is distroless and runs as user 65532, so use `runAsNonRoot` and a read-only root filesystem, which works fine. There is no shell in the image, so use the HTTP probes on `/healthz` rather than an exec probe. `/healthz` allows for gravity runs under `onChange`, but if you run gravity, give the liveness probe a generous `failureThreshold` as well: a probe that kills `serve` in the middle of a run loses the gravity run that run still owed, because the next run finds nothing to change.

## Migrating from nebula-sync

| nebula-sync                                                                                         | Doppler                                                                                                       |
| --------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| `PRIMARY` (`url\|password`)                                                                         | `primary.url` and `primary.password` or `primary.passwordFile`                                                |
| `REPLICAS` (comma-separated `url\|password`)                                                        | `replicas[]`, each with `url` and `password` or `passwordFile`                                                |
| `CRON`                                                                                              | `schedule.cron`, or use `schedule.interval`                                                                   |
| `FULL_SYNC=true`                                                                                    | No equivalent: Doppler is always selective                                                                    |
| `SYNC_GRAVITY_DOMAIN_LIST`                                                                          | `sync.domains`                                                                                                |
| `SYNC_GRAVITY_GROUP`                                                                                | `sync.groups`                                                                                                 |
| `SYNC_CONFIG_DNS`                                                                                   | `sync.dnsHosts` and `sync.cnames`; only hosts and CNAMEs, other `dns.*` keys are not synced                   |
| `SYNC_GRAVITY_AD_LIST`, `SYNC_GRAVITY_AD_LIST_BY_GROUP`                                             | `sync.adlists`                                                                                                |
| `SYNC_GRAVITY_CLIENT`, `SYNC_GRAVITY_CLIENT_BY_GROUP`                                               | `sync.clients`                                                                                                |
| `SYNC_CONFIG_DHCP`, `_NTP`, `_RESOLVER`, `_DATABASE`, `_MISC`, `_DEBUG`, `SYNC_GRAVITY_DHCP_LEASES` | Not supported yet                                                                                             |
| `RUN_GRAVITY`                                                                                       | `sync.adlists.gravity: onChange`, which runs only when adlists changed; `never` matches `RUN_GRAVITY=false`   |
| `CLIENT_SKIP_TLS_VERIFICATION`                                                                      | `http.tlsSkipVerify`                                                                                          |
| `CLIENT_TIMEOUT_SECONDS`                                                                            | `http.timeout`                                                                                                |
| `CLIENT_RETRY_DELAY_SECONDS`                                                                        | Not applicable: `http.retries` uses exponential backoff                                                       |
| `WEBHOOK_SYNC_SUCCESS_URL`, `WEBHOOK_SYNC_FAILURE_URL`                                              | `webhooks.success`, `webhooks.failure`; always a POST with the JSON report, no custom method, body or headers |
| `TZ`                                                                                                | Still honoured for cron and logs                                                                              |

## Development

Tools and tasks come from [mise](https://mise.jdx.dev). Run `mise install` once, then `mise run ci`, which runs every gate CI runs and is the definition of done. `mise run test:go` runs the unit tests, and `mise run test:e2e` runs the end-to-end tests against real Pi-hole containers, which needs Docker. See `CLAUDE.md` for the layout and conventions.

## License

TBD. The maintainer has not chosen a license yet.

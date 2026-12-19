# Doppler

Doppler keeps Pi-hole v6 replicas in step with a primary without restarting FTL.

Tools like nebula-sync copy whole configuration blobs through Teleporter, and every import restarts FTL on every replica, which drops DNS for a moment and re-imports the query history. Doppler works the other way. It reads both sides over the REST API, compares them in memory, and sends only the individual additions, updates and deletions that are needed. A run with nothing to change makes no writes at all.

## What it syncs

Doppler syncs allow and deny domains (exact and regex, with their comment, enabled flag and groups), groups (matched by name), local DNS host records (`dns.hosts`) and CNAME records (`dns.cnameRecords`) from one primary to any number of replicas. It does not sync adlists, clients, DHCP, gravity or any other configuration. Each of the four kinds can be switched off.

## Quick start

Write a configuration file (start from [`examples/doppler.yaml`](examples/doppler.yaml)), then run the container:

```sh
docker run -d --name doppler -p 8080:8080 \
  -v ./doppler.yaml:/etc/doppler/doppler.yaml:ro \
  -v ./secrets:/run/secrets/doppler:ro \
  ghcr.io/aaldebs99/doppler:<version>
```

The image runs `doppler serve` by default. Image tags are `X.Y.Z`, `X.Y` and `latest`. You can also install with Go, or download a release archive (linux and darwin, amd64 and arm64, with a `checksums.txt` you can check with `sha256sum -c --ignore-missing checksums.txt`) from the GitHub releases page:

```sh
go install github.com/aaldebs99/doppler/cmd/doppler@latest
```

The commands are `version`, `validate` (check the configuration and print it with secrets redacted; it does not contact the Pi-holes), `run` (sync once and exit) and `serve` (sync on a schedule and serve `/healthz` and `/status`). `--config PATH` goes before or after the command. On `SIGTERM` or `SIGINT`, both `run` and `serve` finish the sync in progress (and its webhook) before exiting, because a half-synced replica is worse than a slow shutdown; your orchestrator's grace period bounds the wait. The configuration file is the `--config` path, else `$DOPPLER_CONFIG`, else `/etc/doppler/doppler.yaml` if it exists; with none of them the configuration comes from the environment alone. Exit codes are 0 for success, 1 when a sync failed and 2 for a usage or configuration error. Try a new setup with `dryRun: true`, which logs the planned operations and writes nothing.

## The no-restart guarantee, and its limits

Domains, groups and host records never restart FTL. A domain write makes FTL reload its lists, and host records are re-read by dnsmasq's hosts directory watcher. Doppler needs no gravity run for either.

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

| YAML path                  | Environment variable                | Default   | Description                                                                           |
| -------------------------- | ----------------------------------- | --------- | ------------------------------------------------------------------------------------- |
| `primary.url`              | `DOPPLER_PRIMARY_URL`               | none      | Required. Absolute http(s) URL of the primary, without a username or password.        |
| `primary.password`         | `DOPPLER_PRIMARY_PASSWORD`          | empty     | Password or application password. Empty means no authentication.                      |
| `primary.passwordFile`     | `DOPPLER_PRIMARY_PASSWORD_FILE`     | empty     | File holding the password. Exclusive with `primary.password`.                         |
| `replicas[N].url`          | `DOPPLER_REPLICAS_N_URL`            | none      | Required, at least one replica. Must differ from the primary and from other replicas. |
| `replicas[N].password`     | `DOPPLER_REPLICAS_N_PASSWORD`       | empty     | Password for replica N.                                                               |
| `replicas[N].passwordFile` | `DOPPLER_REPLICAS_N_PASSWORD_FILE`  | empty     | File holding the password for replica N. Exclusive with `password`.                   |
| `schedule.interval`        | `DOPPLER_SCHEDULE_INTERVAL`         | unset     | Run every interval, at least `1s`. `serve` needs this or `cron`, not both.            |
| `schedule.cron`            | `DOPPLER_SCHEDULE_CRON`             | unset     | Run on a cron expression, evaluated in the process time zone (`TZ`).                  |
| `sync.domains`             | `DOPPLER_SYNC_DOMAINS`              | `true`    | Sync allow and deny domains.                                                          |
| `sync.groups`              | `DOPPLER_SYNC_GROUPS`               | `true`    | Sync groups.                                                                          |
| `sync.dnsHosts`            | `DOPPLER_SYNC_DNS_HOSTS`            | `true`    | Sync local DNS host records.                                                          |
| `sync.cnames.enabled`      | `DOPPLER_SYNC_CNAMES_ENABLED`       | `true`    | Sync CNAME records.                                                                   |
| `sync.cnames.onChange`     | `DOPPLER_SYNC_CNAMES_ON_CHANGE`     | `restart` | `restart` or `defer`; see the no-restart section.                                     |
| `prune.enabled`            | `DOPPLER_PRUNE_ENABLED`             | `true`    | Delete replica entries that the primary does not have.                                |
| `prune.allowEmptyPrimary`  | `DOPPLER_PRUNE_ALLOW_EMPTY_PRIMARY` | `false`   | Allow pruning a kind down to nothing when the primary has none of it.                 |
| `dryRun`                   | `DOPPLER_DRY_RUN`                   | `false`   | Log planned operations and write nothing.                                             |
| `http.timeout`             | `DOPPLER_HTTP_TIMEOUT`              | `10s`     | Per-request timeout, greater than 0.                                                  |
| `http.retries`             | `DOPPLER_HTTP_RETRIES`              | `3`       | Retries after a failed request, with exponential backoff; 0 or more.                  |
| `http.tlsSkipVerify`       | `DOPPLER_HTTP_TLS_SKIP_VERIFY`      | `false`   | Skip TLS certificate verification, for self-signed Pi-holes.                          |
| `log.level`                | `DOPPLER_LOG_LEVEL`                 | `info`    | `debug`, `info`, `warn` or `error`.                                                   |
| `log.format`               | `DOPPLER_LOG_FORMAT`                | `text`    | `text` or `json`.                                                                     |
| `webhooks.success`         | `DOPPLER_WEBHOOKS_SUCCESS`          | empty     | URL to POST the run report to after a successful run.                                 |
| `webhooks.successFile`     | `DOPPLER_WEBHOOKS_SUCCESS_FILE`     | empty     | File holding the success URL. Exclusive with `webhooks.success`.                      |
| `webhooks.failure`         | `DOPPLER_WEBHOOKS_FAILURE`          | empty     | URL to POST the run report to after a failed run.                                     |
| `webhooks.failureFile`     | `DOPPLER_WEBHOOKS_FAILURE_FILE`     | empty     | File holding the failure URL. Exclusive with `webhooks.failure`.                      |
| `health.listen`            | `DOPPLER_HEALTH_LISTEN`             | `:8080`   | Address of the health endpoint in `serve` mode.                                       |

### Secrets

Passwords and webhook URLs (which usually embed a token) can be given inline, from the environment, or, preferably, as files with the `*File` keys. File contents have trailing newlines trimmed, and a file that is empty or holds only whitespace is an error rather than an empty secret (an empty password would mean no authentication, and an empty webhook URL would silently turn its alerts off). A value and its `*File` twin are mutually exclusive when both come from the file or both from the environment; when the environment sets one of them, it replaces the file's value for the pair, so `DOPPLER_PRIMARY_PASSWORD_FILE` overrides a `primary.password` in the file. Doppler never prints a secret: `validate` and the logs show `[redacted]`. This suits Docker and Kubernetes secrets mounted as files.

Instance URLs must not carry credentials (`http://user:pass@host`): Doppler would not use them, so they are rejected. Use `password` or `passwordFile`.

## Prune and the empty-primary guard

With `prune.enabled` (the default), anything on a replica that the primary lacks is deleted, so the primary is the source of truth. As a safety net, if the primary has none of a kind while a replica has some, Doppler refuses to prune that kind. It fails the run (so the failure webhook fires) with a message telling you to set `prune.allowEmptyPrimary: true` if emptying the replica is intended. A dry run still fails when the guard trips.

## Groups

Groups are matched by name, because numeric IDs differ between instances. The `Default` group is never deleted. Prune never deletes a replica group that a replica adlist, client or domain still uses; such groups are logged as kept. A group deleted on the primary goes from the replicas in the same run that unlinks its domains. With `sync.groups: false`, the replica's groups are its own: a synced domain's membership is the primary's, mapped by name onto groups that already exist on the replica (a primary group the replica lacks is left out, with a warning), plus the domain's memberships on the replica in groups the primary does not have, which Doppler leaves alone.

## Health, status and webhooks

`serve` listens on `health.listen` (default `:8080`). `GET /healthz` answers 200 while the scheduler is alive, including before the first run has finished, and 503 when it has gone stale. `GET /status` returns JSON with the last tick, the period and the last run report: per replica, the counts added, updated and deleted per kind, kept groups, guarded and skipped kinds, warnings, errors and whether FTL restarted or a restart is pending.

If `webhooks.success` or `webhooks.failure` is set, Doppler POSTs that same JSON report (with `User-Agent: doppler`) after a run. The URLs work with healthchecks.io, whose success and `/fail` endpoints accept a POST. Delivery errors are only logged and never fail a run.

## Kubernetes

[`deploy/kubernetes`](deploy/kubernetes) has an example Flux `HelmRelease` for the bjw-s app-template chart, with a ConfigMap and a Secret stub. Set `enableServiceLinks: false`, although Doppler ignores the variables that service links would add for its own Service and any other whose name starts with `doppler`. The image is distroless and runs as user 65532, so use `runAsNonRoot` and a read-only root filesystem, which works fine. There is no shell in the image, so use the HTTP probes on `/healthz` rather than an exec probe.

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
| `SYNC_GRAVITY_AD_LIST*`, `SYNC_GRAVITY_CLIENT*`                                                     | Not supported yet                                                                                             |
| `SYNC_CONFIG_DHCP`, `_NTP`, `_RESOLVER`, `_DATABASE`, `_MISC`, `_DEBUG`, `SYNC_GRAVITY_DHCP_LEASES` | Not supported yet                                                                                             |
| `RUN_GRAVITY`                                                                                       | Not needed: domain changes reload the lists without gravity                                                   |
| `CLIENT_SKIP_TLS_VERIFICATION`                                                                      | `http.tlsSkipVerify`                                                                                          |
| `CLIENT_TIMEOUT_SECONDS`                                                                            | `http.timeout`                                                                                                |
| `CLIENT_RETRY_DELAY_SECONDS`                                                                        | Not applicable: `http.retries` uses exponential backoff                                                       |
| `WEBHOOK_SYNC_SUCCESS_URL`, `WEBHOOK_SYNC_FAILURE_URL`                                              | `webhooks.success`, `webhooks.failure`; always a POST with the JSON report, no custom method, body or headers |
| `TZ`                                                                                                | Still honoured for cron and logs                                                                              |

## Development

Tools and tasks come from [mise](https://mise.jdx.dev). Run `mise install` once, then `mise run ci`, which runs every gate CI runs and is the definition of done. `mise run test:go` runs the unit tests, and `mise run test:e2e` runs the end-to-end tests against real Pi-hole containers, which needs Docker. See `CLAUDE.md` for the layout and conventions.

## License

TBD. The maintainer has not chosen a license yet.

# Doppler on Kubernetes

These manifests run `doppler serve` through the bjw-s app-template chart. They are an example to adapt, not a drop-in install.

`helmrelease.yaml` is a Flux `HelmRelease` that takes its chart from an `OCIRepository` named `app-template`, which you provide. `configmap.yaml` holds `doppler.yaml`, mounted at `/etc/doppler/doppler.yaml`. `secret.example.yaml` shows the two keys the config reads as password files under `/run/secrets/doppler/`; create the real Secret with SOPS or ExternalSecrets rather than committing it. Replace the placeholder image tag `X.Y.Z` with a release (image tags have no leading `v`).

The pod runs as user 65532 with a read-only root filesystem, no privilege escalation and all capabilities dropped. The image is distroless and has no shell, so the probes are HTTP checks of `/healthz` on port 8080. `enableServiceLinks` is off, and the Service on port 8080 makes `/status` reachable for a quick look at the last run. The `reloader.stakater.com/auto` annotation restarts the pod when the ConfigMap or Secret changes; drop it if you do not run Reloader.

Adjust the instance URLs in the ConfigMap to your Pi-hole Services. Every replica needs FTL v6.3 or newer.

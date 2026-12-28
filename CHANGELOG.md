# Changelog

## [0.1.1](https://github.com/aaldebs99/Doppler/compare/v0.1.0...v0.1.1) (2026-12-28)


### Bug Fixes

* **go:** update module github.com/adhocore/gronx (v1.20.17 → v1.20.18) ([#13](https://github.com/aaldebs99/Doppler/issues/13)) ([62c4e96](https://github.com/aaldebs99/Doppler/commit/62c4e963cbb30b613600acc47fba34cd21973b03))


### Documentation

* add the Doppler logo ([37ccba4](https://github.com/aaldebs99/Doppler/commit/37ccba4361a6d25eb3b0b87990210ae4c1c8d8ec))
* add the Doppler logo ([27c5b84](https://github.com/aaldebs99/Doppler/commit/27c5b843b3c2bc4f41a1b7f6a639739e93f76c5e))


### Continuous Integration

* **github-action:** Update action googleapis/release-please-action (v5.0.3 → v5.0.4) ([#7](https://github.com/aaldebs99/Doppler/issues/7)) ([e15c01a](https://github.com/aaldebs99/Doppler/commit/e15c01abd4b783ec8d5a00077b8559fef2b95447))


### Miscellaneous Chores

* **docs:** update README add license ([d70fcc2](https://github.com/aaldebs99/Doppler/commit/d70fcc2ecbfd17aba3004f9cced378b4a3e23887))

## 0.1.0 (2026-12-21)


### Features

* add scheduler, health endpoints and webhooks ([e2b4c7d](https://github.com/aaldebs99/Doppler/commit/e2b4c7dc0ead178a531c14701b17e09f69e95351))
* **cli:** run, serve, validate and version commands ([e1ff4f3](https://github.com/aaldebs99/Doppler/commit/e1ff4f3f5e008e4563b4adf6fb78e1e75d1e4db9))
* **config:** sync.adlists and sync.clients; document every key in config/doppler.example.yaml ([2a1c211](https://github.com/aaldebs99/Doppler/commit/2a1c211dffc193c30cf055d8994f34103b7ace2f))
* **config:** YAML config with env overrides and secret files ([5bc6f47](https://github.com/aaldebs99/Doppler/commit/5bc6f4737aa66ad9ebc3b19ebf878ab5e7ffd7e0))
* **diff:** add generic keyed diff ([e6527b5](https://github.com/aaldebs99/Doppler/commit/e6527b51ec6924dedb60643d5a07a4942c75e29e))
* **pihole:** adlist and client CRUD, and a streaming gravity run ([460bd82](https://github.com/aaldebs99/Doppler/commit/460bd8235b21ab0b67729804270e0f3bc7168248))
* **pihole:** groups, domains, config items, lists, clients and restart ([0d229ce](https://github.com/aaldebs99/Doppler/commit/0d229ce8c546339e36a6bebe9878ae9b611f5b4a))
* **pihole:** HTTP client core with auth, retries and typed errors ([abcc13a](https://github.com/aaldebs99/Doppler/commit/abcc13aa295fadba2c0a212dbf96b431282cd171))
* **pihole:** read FTL uptime ([7629b7a](https://github.com/aaldebs99/Doppler/commit/7629b7a2c00536ec5b0c8c568b8229c155b1b9a6))
* **syncer:** apply plans with ordered writes, CNAME restart policy and reporting ([8fdc37d](https://github.com/aaldebs99/Doppler/commit/8fdc37d741e5fa6a8d1fb60d7b79817ba9650137))
* **syncer:** pure planner with guards and group protection ([782a668](https://github.com/aaldebs99/Doppler/commit/782a6688ba96b3a73560c22a8cab90c01b43b67e))
* **syncer:** sync adlists and clients, with an optional gravity run ([958ffcf](https://github.com/aaldebs99/Doppler/commit/958ffcf625dd8e6e27ed20615488ee5f102b9609))


### Bug Fixes

* **cli:** accept flags after the subcommand and reject stray arguments ([541764f](https://github.com/aaldebs99/Doppler/commit/541764f6a0c75ec261bb7a1e10e40da79304600e))
* **cli:** finish the current sync before serve shuts down ([4803087](https://github.com/aaldebs99/Doppler/commit/4803087ae54ad0d8f9f40d337085e9aa4865a187))
* **cli:** finish the current sync on SIGTERM in run; report module version ([ac450b5](https://github.com/aaldebs99/Doppler/commit/ac450b5ce33099dd6b30d1dd856d6df260f0d862))
* **cli:** keep /healthz alive through gravity runs ([1c08903](https://github.com/aaldebs99/Doppler/commit/1c08903b500da40fbb6332e97fa7b8820262f102))
* **config:** reject URL credentials and empty secret files; env wins for secret pairs; ignore service links ([b0fb8f3](https://github.com/aaldebs99/Doppler/commit/b0fb8f3ec304736adb960473b30090930d8493ad))
* **pihole:** refuse redirects and never retry restartdns ([48eafe7](https://github.com/aaldebs99/Doppler/commit/48eafe74a46a29487ab33f7816e90370d52d7aaa))
* **pihole:** reject config responses without value or flags ([39fdf7f](https://github.com/aaldebs99/Doppler/commit/39fdf7fcd1758e4bc4f032a82454a87bd0e869a6))
* **pihole:** retry transient body-read failures ([c4923f9](https://github.com/aaldebs99/Doppler/commit/c4923f9919670230048e4594c0f751a80086fa68))
* **pihole:** truncate gravity failure messages ([39179d8](https://github.com/aaldebs99/Doppler/commit/39179d8e738566623a37f5e90455521c9534ccc3))
* redact adlist URLs in logs, errors and reports ([76216ad](https://github.com/aaldebs99/Doppler/commit/76216ad0aaa42e2b9b130d9660c66a00bbc9a552))
* **syncer:** clear pending restart once FTL has restarted ([8210de6](https://github.com/aaldebs99/Doppler/commit/8210de615e276f7735579f422fd4e1d9fd30c796))
* **syncer:** delete unlinked groups in one run and keep replica-local memberships ([6921bd0](https://github.com/aaldebs99/Doppler/commit/6921bd0284b82efaa74d6d63c34c3af7fb4d3cf5))
* **syncer:** gravity only for new or re-enabled adlists ([0f03cf0](https://github.com/aaldebs99/Doppler/commit/0f03cf02441038e0c56bb6acd41eea5bb30b8bd2))
* **syncer:** harden gravity (409 wording, re-login, skip after failed restart wait, remedy) ([222fab2](https://github.com/aaldebs99/Doppler/commit/222fab2c74001d03ba9133eee46ec0b52d4e4a3e))
* **syncer:** report empty collections as [] and {}, never null ([fa626a1](https://github.com/aaldebs99/Doppler/commit/fa626a1de4f7490e245c4fe4c4e755470c0fabd6))
* **syncer:** serialise FTL restarts and restart on unknown-outcome CNAME writes ([0d95fb3](https://github.com/aaldebs99/Doppler/commit/0d95fb3bbfd032d6283b494bd85054af19aea623))
* **xtask:** ignore inherited GIT_* env when locating the repo ([5e47a73](https://github.com/aaldebs99/Doppler/commit/5e47a734660b40f05548c41c2ba12cef6b6ae0f8))


### Documentation

* adlist and client sync, gravity, and the documented example config ([1624de5](https://github.com/aaldebs99/Doppler/commit/1624de5d84211306e015e9be0e66679e4d73966e))
* gravity only for new or re-enabled adlists; gravityRan, interface clients, six kinds ([d8bfebf](https://github.com/aaldebs99/Doppler/commit/d8bfebf94fd8af687817ce71611691f81ad967f3))
* README, example config and Kubernetes example ([630ca5e](https://github.com/aaldebs99/Doppler/commit/630ca5e3f6ead576b92c0e1c7117fc3e61964d76))
* redirects, URL credentials, empty secret files, serialised restarts, groups-off memberships ([c205e33](https://github.com/aaldebs99/Doppler/commit/c205e3389a3f4faeffbf8b28677da4647a2dbda4))


### Tests

* assert the literal escaped adlist path and tidy syncer test names ([c685628](https://github.com/aaldebs99/Doppler/commit/c68562833cce1cf7c6255901f62f70b5e111d911))
* **cli:** bound the in-flight shutdown test ([1a5a897](https://github.com/aaldebs99/Doppler/commit/1a5a897ae35b65843eab130fd6dee5d05ef3be18))
* **config:** reject stale Var lines in the example ([01f8979](https://github.com/aaldebs99/Doppler/commit/01f8979bb7dbcfce015d9ab6c87a46a81fbe811b))
* **e2e:** bound the gravity scenario so a stall fails cleanly ([766719d](https://github.com/aaldebs99/Doppler/commit/766719d98ce046cad9c94d59792c7fb331b85d9a))
* **e2e:** cover the official Pi-hole image and the hardened serve container ([5a72fab](https://github.com/aaldebs99/Doppler/commit/5a72fab1762364a9545bdf1065f7fe2852d7035d))
* **e2e:** document the image choice ([231d430](https://github.com/aaldebs99/Doppler/commit/231d430ae80ce8dff6efcb81ad15f562ad053064))
* **e2e:** exercise client PUT by replica spelling and adlist delete escaping ([46d6ed9](https://github.com/aaldebs99/Doppler/commit/46d6ed9ae9334e9480965735c5346c051d19fc78))
* **e2e:** sync adlists and clients, and run gravity on change ([fccb111](https://github.com/aaldebs99/Doppler/commit/fccb111c80084e4aea3ad31dcfeaa4d5bc6a75b8))
* **e2e:** verify sync against real Pi-hole containers without FTL restarts ([35d6b05](https://github.com/aaldebs99/Doppler/commit/35d6b0592132af1ca9aecc367044e7e1cadc88aa))
* **syncer:** make the groups empty-primary guard case discriminating ([742fdae](https://github.com/aaldebs99/Doppler/commit/742fdae44db6098a99ed642757626363ebe6fa8e))


### Build System

* scaffold Go module, mise toolchain and git hooks ([27c8794](https://github.com/aaldebs99/Doppler/commit/27c87944569ffb0d637d2d2e715ceb4d680a4a60))
* **xtask:** port ratchets and ci-parity to Go ([5e1aff4](https://github.com/aaldebs99/Doppler/commit/5e1aff4a52c64e3c0bc9ca9b9317d4705ac3e86d))


### Continuous Integration

* add CI, release and PR-title workflows, Dockerfile, Renovate and changelog config ([71f9b17](https://github.com/aaldebs99/Doppler/commit/71f9b174d50258469f5a79307a2aa7e3d0051d20))
* **image:** dry-run the image build on PRs and publish :main ([0a10047](https://github.com/aaldebs99/Doppler/commit/0a1004774563efa28caf4f1859749cfd5696b75e))
* pin validator from Docker Hub and restrict release tags ([a5e85e8](https://github.com/aaldebs99/Doppler/commit/a5e85e882e08b8bcd7956ca4bbd9cce4be6f5c72))
* publish the release only after binaries and image succeed ([3b1f3f8](https://github.com/aaldebs99/Doppler/commit/3b1f3f8a46d13d60dae73201bdcab2463ab57739))
* **release:** cut releases with release-please ([94d5a28](https://github.com/aaldebs99/Doppler/commit/94d5a28ad0110f1dbe92d026e4dd9da22fc95386))


### Miscellaneous Chores

* initial commit ([6bf5948](https://github.com/aaldebs99/Doppler/commit/6bf5948704019328b30805a681a139e998c80d4d))

# Changelog

## [0.38.1](https://github.com/authara-org/authara/compare/v0.38.0...v0.38.1) (2026-12-27)


### Bug Fixes

* enable empty owner setup and cache sealed state ([#109](https://github.com/authara-org/authara/issues/109)) ([dafcf70](https://github.com/authara-org/authara/commit/dafcf7057823439ddefb71d105da39249b9281a8))

## [0.38.0](https://github.com/authara-org/authara/compare/v0.37.0...v0.38.0) (2026-12-27)


### ⚠ BREAKING CHANGES

* A fresh installation requires `AUTHARA_SETUP_KEY` and a completed owner claim before normal browser and API authentication becomes available. Sealed installations retain their existing behavior.

### Features

* require first-operator setup on fresh installations ([#107](https://github.com/authara-org/authara/issues/107)) ([c8a2ab2](https://github.com/authara-org/authara/commit/c8a2ab257bf9875ebf85b90654314f187ea260d7))

## [0.37.0](https://github.com/authara-org/authara/compare/v0.36.0...v0.37.0) (2026-12-10)


### Features

* add instance setup and staff accounts (BAU-637–BAU-644) ([#105](https://github.com/authara-org/authara/issues/105)) ([47f9296](https://github.com/authara-org/authara/commit/47f92965e05ba2de9a6d76a3e8f2c9a3c9972e9c))

## [0.36.0](https://github.com/authara-org/authara/compare/v0.35.0...v0.36.0) (2026-11-21)


### Features

* **api:** add internal invitation management ([#103](https://github.com/authara-org/authara/issues/103)) ([0b11db1](https://github.com/authara-org/authara/commit/0b11db1e785d8c995ff6ae26646444247e320612))

## [0.35.0](https://github.com/authara-org/authara/compare/v0.34.0...v0.35.0) (2026-11-20)


### Features

* **auth:** support orgless single-mode sessions ([#101](https://github.com/authara-org/authara/issues/101)) ([5ca87b0](https://github.com/authara-org/authara/commit/5ca87b00344c670cacb2c42fd1ae61bfd221a716))

## [0.34.0](https://github.com/authara-org/authara/compare/v0.33.1...v0.34.0) (2026-11-20)


### Features

* **api:** add internal user lookup ([#99](https://github.com/authara-org/authara/issues/99)) ([9c63e6d](https://github.com/authara-org/authara/commit/9c63e6d44300b48c088b1116ca01314ca4a845fe))

## [0.33.1](https://github.com/authara-org/authara/compare/v0.33.0...v0.33.1) (2026-11-17)


### Bug Fixes

* **auth:** preserve allowlist entries on account deletion ([#97](https://github.com/authara-org/authara/issues/97)) ([949753b](https://github.com/authara-org/authara/commit/949753bf4f4efb030dfdc475229c7d8f10aab8e2))

## [0.33.0](https://github.com/authara-org/authara/compare/v0.32.0...v0.33.0) (2026-11-11)


### Features

* bootstrap multiple allowed emails ([#95](https://github.com/authara-org/authara/issues/95)) ([342648c](https://github.com/authara-org/authara/commit/342648c4cc0bdc5424f0a800b6c1e6ec43746e3a))

## [0.32.0](https://github.com/authara-org/authara/compare/v0.31.1...v0.32.0) (2026-11-08)


### Features

* **observability:** add privacy-safe structured logging ([4c6dea6](https://github.com/authara-org/authara/commit/4c6dea60d21870c8b7f7aa795fe7ee0d17bbfe4c))

## [0.31.1](https://github.com/authara-org/authara/compare/v0.31.0...v0.31.1) (2026-11-05)


### Bug Fixes

* delete sole-member organization with user ([#91](https://github.com/authara-org/authara/issues/91)) ([0a0f51c](https://github.com/authara-org/authara/commit/0a0f51ccdcc37771af308a98a8d364d29c217aca))

## [0.31.0](https://github.com/authara-org/authara/compare/v0.30.2...v0.31.0) (2026-11-04)


### Features

* **webhooks:** add atomic registration completion event ([#89](https://github.com/authara-org/authara/issues/89)) ([051cae9](https://github.com/authara-org/authara/commit/051cae9a1b384ddb43cd5570e898f2ac64ce9f0f))

## [0.30.2](https://github.com/authara-org/authara/compare/v0.30.1...v0.30.2) (2026-11-04)


### Bug Fixes

* **migrations:** reconcile duplicate password reset rows ([#88](https://github.com/authara-org/authara/issues/88)) ([abbbcdf](https://github.com/authara-org/authara/commit/abbbcdf369522021a0f88327a91c19b6ca769ac6))
* **migrations:** repair password reset user uniqueness ([#86](https://github.com/authara-org/authara/issues/86)) ([8079965](https://github.com/authara-org/authara/commit/8079965f408cb58a0cb58a074bb261bda14cbd9b))

## [0.30.1](https://github.com/authara-org/authara/compare/v0.30.0...v0.30.1) (2026-11-04)


### Bug Fixes

* **webhooks:** deliver queued events without polling delay ([#84](https://github.com/authara-org/authara/issues/84)) ([da4ed1a](https://github.com/authara-org/authara/commit/da4ed1ab83a434947a6cdece818608f78e9ddc73))

## [0.30.0](https://github.com/authara-org/authara/compare/v0.29.0...v0.30.0) (2026-10-30)


### Features

* **organizations:** add invitation delivery profiles ([#79](https://github.com/authara-org/authara/issues/79)) ([e838fb7](https://github.com/authara-org/authara/commit/e838fb7dcb9955b0153fbdb9ae02b88eb54e5a22))

## [0.29.0](https://github.com/authara-org/authara/compare/v0.28.0...v0.29.0) (2026-10-27)


### Features

* **config:** add custom browser error page URLs ([#77](https://github.com/authara-org/authara/issues/77)) ([bcd9417](https://github.com/authara-org/authara/commit/bcd941727f5362ce46e85a4e8462e8065e3c0fe0))

## [0.28.0](https://github.com/authara-org/authara/compare/v0.27.0...v0.28.0) (2026-10-27)


### Features

* add operator-controlled user UI toggle ([#74](https://github.com/authara-org/authara/issues/74)) ([3bcdb06](https://github.com/authara-org/authara/commit/3bcdb060e1e3790ac7e0c7910fb51d0a41d542fb))

## [0.27.0](https://github.com/authara-org/authara/compare/v0.26.1...v0.27.0) (2026-10-26)


### Features

* **oauth:** support native Apple client IDs ([#72](https://github.com/authara-org/authara/issues/72)) ([d2fed3b](https://github.com/authara-org/authara/commit/d2fed3b88ddad39f82a6e8bc9b7afb6dd878073e))

## [0.26.1](https://github.com/authara-org/authara/compare/v0.26.0...v0.26.1) (2026-10-17)


### Bug Fixes

* **auth:** harden social session handling ([#68](https://github.com/authara-org/authara/issues/68)) ([5c9bdcd](https://github.com/authara-org/authara/commit/5c9bdcd998196a83e2a74a2bf78a7c5e2cb3c995))

## [0.26.0](https://github.com/authara-org/authara/compare/v0.25.0...v0.26.0) (2026-10-17)


### Features

* **auth:** add native session transport ([#66](https://github.com/authara-org/authara/issues/66)) ([7dcd5b0](https://github.com/authara-org/authara/commit/7dcd5b00775748e91ef144326157925b4004133e))

## [0.25.0](https://github.com/authara-org/authara/compare/v0.24.0...v0.25.0) (2026-10-14)


### ⚠ BREAKING CHANGES

* publish Ed25519 verification keys ([#64](https://github.com/authara-org/authara/issues/64))

### Features

* publish Ed25519 verification keys ([#64](https://github.com/authara-org/authara/issues/64)) ([5859111](https://github.com/authara-org/authara/commit/58591118ec0d346cebf23037fcde8d10d73f84b0))

## [0.24.0](https://github.com/authara-org/authara/compare/v0.23.0...v0.24.0) (2026-10-11)


### Features

* **auth:** add Microsoft authentication ([#62](https://github.com/authara-org/authara/issues/62)) ([92d2db0](https://github.com/authara-org/authara/commit/92d2db09ae6713a7fe7833a1ae4f0b01c8d3b0d4))

## [0.23.0](https://github.com/authara-org/authara/compare/v0.22.0...v0.23.0) (2026-10-11)


### ⚠ BREAKING CHANGES

* **auth:** add symmetric provider recovery and Google code flow ([#60](https://github.com/authara-org/authara/issues/60))

### Features

* **auth:** add symmetric provider recovery and Google code flow ([#60](https://github.com/authara-org/authara/issues/60)) ([526c175](https://github.com/authara-org/authara/commit/526c1757ce293705edfd897061e0168e3d54cd7a))

## [0.22.0](https://github.com/authara-org/authara/compare/v0.21.1...v0.22.0) (2026-10-08)


### Features

* **auth:** add Apple authentication and platform hardening ([#55](https://github.com/authara-org/authara/issues/55)) ([8126d5e](https://github.com/authara-org/authara/commit/8126d5e4350259c383207395cc0a6af2313a187c))

## [0.21.1](https://github.com/authara-org/authara/compare/v0.21.0...v0.21.1) (2026-09-12)


### Bug Fixes

* **test:** isolate recent user count assertion ([#52](https://github.com/authara-org/authara/issues/52)) ([1f22cec](https://github.com/authara-org/authara/commit/1f22cecfc02158fee44f5591943d720b5b44e7e9))

## [0.21.0](https://github.com/authara-org/authara/compare/v0.20.0...v0.21.0) (2026-09-12)


### Features

* add live runtime configuration ([#50](https://github.com/authara-org/authara/issues/50)) ([b61b2e3](https://github.com/authara-org/authara/commit/b61b2e3962ce5e18828220f1ac34884494c04554))

## [0.20.0](https://github.com/authara-org/authara/compare/v0.19.0...v0.20.0) (2026-09-09)


### Features

* **email:** add operator-managed transactional templates ([#48](https://github.com/authara-org/authara/issues/48)) ([e131308](https://github.com/authara-org/authara/commit/e131308f628078d96a96e510ec9819bccde2f1a0))

## [0.19.0](https://github.com/authara-org/authara/compare/v0.18.0...v0.19.0) (2026-09-04)


### Features

* **observability:** add opt-in Prometheus metrics ([d44940a](https://github.com/authara-org/authara/commit/d44940a74dcc219d6c1d8a8ca63e2bdef025853f))

## [0.18.0](https://github.com/authara-org/authara/compare/v0.17.0...v0.18.0) (2026-09-04)


### Features

* **contract:** publish access-token revocation keys ([#44](https://github.com/authara-org/authara/issues/44)) ([7d8d726](https://github.com/authara-org/authara/commit/7d8d7261604d15f216050078129e236439363b57))

## [0.17.0](https://github.com/authara-org/authara/compare/v0.16.0...v0.17.0) (2026-09-03)


### ⚠ BREAKING CHANGES

* **api:** support login with username ([#41](https://github.com/authara-org/authara/issues/41))

### Features

* **api:** support login with username ([#41](https://github.com/authara-org/authara/issues/41)) ([92502c8](https://github.com/authara-org/authara/commit/92502c89b3b98286a8886d070ac6e08d75ff5740))

## [0.16.0](https://github.com/authara-org/authara/compare/v0.15.0...v0.16.0) (2026-09-02)


### Features

* add account and invitation APIs ([0f57c34](https://github.com/authara-org/authara/commit/0f57c34f4e06ddcc1270698d586dd9556c3b16bd))
* **release:** automate Core-driven SDK releases ([7df8674](https://github.com/authara-org/authara/commit/7df8674e48afba2d064d5736a473f4ca3201b25c))


### Bug Fixes

* **release:** include unreleased SDK changes ([0cb8984](https://github.com/authara-org/authara/commit/0cb898409a0ab8ff9aaed5baf659a377515f1c66))

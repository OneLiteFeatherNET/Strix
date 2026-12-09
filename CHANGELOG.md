# Changelog

## [1.6.0](https://github.com/OneLiteFeatherNET/Strix/compare/v1.5.0...v1.6.0) (2026-12-09)


### Features

* **api:** expose the simulated server in the stats ([#30](https://github.com/OneLiteFeatherNET/Strix/issues/30)) ([e030979](https://github.com/OneLiteFeatherNET/Strix/commit/e030979d6e486979e8e555404d5f680563d2d54d))


### Documentation

* **openspec:** propose expose-simulation-stats ([#28](https://github.com/OneLiteFeatherNET/Strix/issues/28)) ([b118dd5](https://github.com/OneLiteFeatherNET/Strix/commit/b118dd587f7262ea33ac4f93bce1740bcd224ae8))

## [1.5.0](https://github.com/OneLiteFeatherNET/Strix/compare/v1.4.0...v1.5.0) (2026-12-07)


### Features

* **api:** add approximate bot coordinates and the map endpoint ([#26](https://github.com/OneLiteFeatherNET/Strix/issues/26)) ([625624b](https://github.com/OneLiteFeatherNET/Strix/commit/625624b7c071a9577c5ff807616d54e01f210b9d))


### Documentation

* **openspec:** propose add-bot-coordinates ([#24](https://github.com/OneLiteFeatherNET/Strix/issues/24)) ([22f4dd2](https://github.com/OneLiteFeatherNET/Strix/commit/22f4dd23f3d777d6a2ee7d5ed3aa6e51bf51a8b0))

## [1.4.0](https://github.com/OneLiteFeatherNET/Strix/compare/v1.3.0...v1.4.0) (2026-12-06)


### Features

* **api:** manage escalating rate-limit bans and show traffic per bot ([#22](https://github.com/OneLiteFeatherNET/Strix/issues/22)) ([7f71558](https://github.com/OneLiteFeatherNET/Strix/commit/7f71558cc2cff57a7828658bbdf4be1519cb85a5))

## [1.3.0](https://github.com/OneLiteFeatherNET/Strix/compare/v1.2.2...v1.3.0) (2026-12-06)


### Features

* **api:** expose usernames and shortened client uuids of login attempts ([#20](https://github.com/OneLiteFeatherNET/Strix/issues/20)) ([a883f2b](https://github.com/OneLiteFeatherNET/Strix/commit/a883f2b6df30fc35de5c94c9bf2658b154d2d392))


### Documentation

* **openspec:** add escalating bans to track-rate-limit-and-traffic ([#21](https://github.com/OneLiteFeatherNET/Strix/issues/21)) ([d3e0c5d](https://github.com/OneLiteFeatherNET/Strix/commit/d3e0c5dd89c7d4a2b469283d99918c763ca4a160))
* **openspec:** propose expose-login-identity ([#17](https://github.com/OneLiteFeatherNET/Strix/issues/17)) ([73df0f0](https://github.com/OneLiteFeatherNET/Strix/commit/73df0f0e5b70cb6c39031600860dbb76645cd000))
* **openspec:** propose track-rate-limit-and-traffic ([#18](https://github.com/OneLiteFeatherNET/Strix/issues/18)) ([945bff7](https://github.com/OneLiteFeatherNET/Strix/commit/945bff71e667d613ba1f1235cd8d04f66d58d886))

## [1.2.2](https://github.com/OneLiteFeatherNET/Strix/compare/v1.2.1...v1.2.2) (2026-12-06)


### Bug Fixes

* **ingest:** skip events from non-public source addresses ([#15](https://github.com/OneLiteFeatherNET/Strix/issues/15)) ([a5025a0](https://github.com/OneLiteFeatherNET/Strix/commit/a5025a04e8756b95bf6851ac29113780c9be5f90))

## [1.2.1](https://github.com/OneLiteFeatherNET/Strix/compare/v1.2.0...v1.2.1) (2026-12-06)


### Bug Fixes

* **api:** notify only bots that changed in the batch ([#13](https://github.com/OneLiteFeatherNET/Strix/issues/13)) ([fe591ce](https://github.com/OneLiteFeatherNET/Strix/commit/fe591cec150367edd666199ae0fb9b685fa0060a))

## [1.2.0](https://github.com/OneLiteFeatherNET/Strix/compare/v1.1.0...v1.2.0) (2026-12-05)


### Features

* **api:** stream bot activity as server-sent events ([#11](https://github.com/OneLiteFeatherNET/Strix/issues/11)) ([a7b9318](https://github.com/OneLiteFeatherNET/Strix/commit/a7b93184db9bac7c23a80107aa9d75d20611e6ec))

## [1.1.0](https://github.com/OneLiteFeatherNET/Strix/compare/v1.0.1...v1.1.0) (2026-12-05)


### Features

* **api:** add the bot groups endpoint ([#10](https://github.com/OneLiteFeatherNET/Strix/issues/10)) ([119ea5f](https://github.com/OneLiteFeatherNET/Strix/commit/119ea5f81dc5568d08e55569be45a37b2ea254b6))


### Documentation

* **openspec:** propose add-activity-stream ([#8](https://github.com/OneLiteFeatherNET/Strix/issues/8)) ([c0f35c9](https://github.com/OneLiteFeatherNET/Strix/commit/c0f35c9431cc61a94f482744f893cc2e41173a1a))
* **openspec:** propose add-bot-groups ([#7](https://github.com/OneLiteFeatherNET/Strix/issues/7)) ([758ab00](https://github.com/OneLiteFeatherNET/Strix/commit/758ab009e5aa039f6ef1e1a221e3a2fbaad707ad))

## [1.0.1](https://github.com/OneLiteFeatherNET/Strix/compare/v1.0.0...v1.0.1) (2026-12-05)


### Bug Fixes

* **api:** include the in-progress bucket in the stats series ([#5](https://github.com/OneLiteFeatherNET/Strix/issues/5)) ([7f9332e](https://github.com/OneLiteFeatherNET/Strix/commit/7f9332e57ddedb7c000208b628c78404953aaaa1))

## 1.0.0 (2026-12-05)


### Features

* **api:** serve honeypot statistics and bot profiles ([#3](https://github.com/OneLiteFeatherNET/Strix/issues/3)) ([b6a87af](https://github.com/OneLiteFeatherNET/Strix/commit/b6a87afe8ad65a7c87ff1f794b6f8ce7872af84c))


### Documentation

* **openspec:** propose add-stats-api ([#2](https://github.com/OneLiteFeatherNET/Strix/issues/2)) ([4fa1322](https://github.com/OneLiteFeatherNET/Strix/commit/4fa1322635979bbd2b32bb06a55c416d1bc48e89))

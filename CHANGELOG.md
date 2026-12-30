# Changelog

## [0.4.0](https://github.com/sfrieds3/repos/compare/v0.3.0...v0.4.0) (2026-12-30)


### Features

* add JSON output to list and status ([#22](https://github.com/sfrieds3/repos/issues/22)) ([bebbd5b](https://github.com/sfrieds3/repos/commit/bebbd5b13230d183ded23118f17c745d20608bac))

## [0.3.0](https://github.com/sfrieds3/repos/compare/v0.2.2...v0.3.0) (2026-12-24)


### Features

* show progress while inspecting and syncing ([#19](https://github.com/sfrieds3/repos/issues/19)) ([fda9fa2](https://github.com/sfrieds3/repos/commit/fda9fa2a14efc43dbc48caabc06b6100a0ad6c91))

## [0.2.2](https://github.com/sfrieds3/repos/compare/v0.2.1...v0.2.2) (2026-12-23)


### Bug Fixes

* show the checkout name in hook output ([#16](https://github.com/sfrieds3/repos/issues/16)) ([b5ca79d](https://github.com/sfrieds3/repos/commit/b5ca79dcf64139c92fc7f560cb04b0d21089749c))

## [0.2.1](https://github.com/sfrieds3/repos/compare/v0.2.0...v0.2.1) (2026-12-19)


### Bug Fixes

* advance remote-tracking refs with checkouts ([#14](https://github.com/sfrieds3/repos/issues/14)) ([dd28d34](https://github.com/sfrieds3/repos/commit/dd28d34687f680944f21736d08341182572afae7))
* invoke git upload-pack for SSH checkout tip imports ([#13](https://github.com/sfrieds3/repos/issues/13)) ([9cd9df8](https://github.com/sfrieds3/repos/commit/9cd9df815ac15ba4c26347b15075656b43f3b2ea))


### Performance

* deduplicate comparison tip imports by OID ([#12](https://github.com/sfrieds3/repos/issues/12)) ([cc3d30a](https://github.com/sfrieds3/repos/commit/cc3d30aa638803849be7f3949124fa98d4d9cb49))

## [0.2.0](https://github.com/sfrieds3/repos/compare/v0.1.3...v0.2.0) (2026-12-18)


### Features

* filter repos status to pending updates ([#10](https://github.com/sfrieds3/repos/issues/10)) ([f2a2126](https://github.com/sfrieds3/repos/commit/f2a2126f98bbc7abf573f653d497506ad1f5779e))


### Performance

* speed up status by borrowing local objects and fanning out ([#9](https://github.com/sfrieds3/repos/issues/9)) ([8fa05ad](https://github.com/sfrieds3/repos/commit/8fa05ada4fee6e2a708a43f55be381dbd1a15d5b))

## [0.1.3](https://github.com/sfrieds3/repos/compare/v0.1.2...v0.1.3) (2026-12-18)


### Bug Fixes

* remove trailing separator from SSH command ([2bd91ad](https://github.com/sfrieds3/repos/commit/2bd91ad10a29cfef333160c4191909b53fd139e7))


### Performance

* parallelize multi-repo pull and sync ([#6](https://github.com/sfrieds3/repos/issues/6)) ([a312dab](https://github.com/sfrieds3/repos/commit/a312dabdd0371f1675468dca9eb82d6798550635))

## [0.1.2](https://github.com/sfrieds3/repos/compare/v0.1.1...v0.1.2) (2026-12-17)


### Bug Fixes

* accept list shorthand for post-sync hooks ([#4](https://github.com/sfrieds3/repos/issues/4)) ([2223482](https://github.com/sfrieds3/repos/commit/2223482da14e9f3cff2fd317cd89faa52446b1f7))

## [0.1.1](https://github.com/sfrieds3/repos/compare/v0.1.0...v0.1.1) (2026-12-15)


### Bug Fixes

* indent hook output under its header ([#2](https://github.com/sfrieds3/repos/issues/2)) ([1629cb3](https://github.com/sfrieds3/repos/commit/1629cb31f1a6ee122ab112b54a0abe200fad0e3f))

## 0.1.0 (2026-12-15)


### Features

* port repos to Go with post-sync hooks ([1b4c700](https://github.com/sfrieds3/repos/commit/1b4c700adc6cdd529c5ebba3f3e1de7fabd14427))

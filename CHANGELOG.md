# Changelog

## [0.2.0](https://github.com/ken8203/cairn/compare/v0.1.0...v0.2.0) (2026-12-31)


### Features

* **cli:** add cairn ask for questions only the user can answer ([5c6aa47](https://github.com/ken8203/cairn/commit/5c6aa4771faebfee7d3e7de7fe4eb0abed2adf11))
* **host:** follow the Rex panel when it is docked ([094e8f0](https://github.com/ken8203/cairn/commit/094e8f074163e1c3d2cc1a0f3fc9645f9f09d5ed))
* **host:** follow the Rex panel when it is docked ([a503d0e](https://github.com/ken8203/cairn/commit/a503d0e2710f5962616e4b06106a71cbc89c3e1b))
* **machine:** show each machine's cairn version ([b45f142](https://github.com/ken8203/cairn/commit/b45f142aeb28fdb5e24cd83c03e04d359d09f80b))
* **machine:** show each machine's cairn version in cairn machines ([fa30662](https://github.com/ken8203/cairn/commit/fa3066255278c0631d14447269a092211ea21769))
* show what needs the user first, with cairn ask ([7b3dbfa](https://github.com/ken8203/cairn/commit/7b3dbfac47c967f07c96be0be147d1b0ee2cd321))
* **trail:** add cairn rm to remove trails ([27a0ff3](https://github.com/ken8203/cairn/commit/27a0ff3d6fdce925eca4c6f2b571e892f331fe62))
* **trail:** add cairn rm to remove trails ([e13b82d](https://github.com/ken8203/cairn/commit/e13b82d7c5adbcf0943273d8cf2b558deaf93b5d))
* **ui:** group the panel's steps and fold its notes ([126c7c3](https://github.com/ken8203/cairn/commit/126c7c3f2a0adee30a2d18e0f9da383223f6df67))
* **ui:** group the panel's steps, fold its notes and wrap long rows ([c509241](https://github.com/ken8203/cairn/commit/c5092416b5bf71a08a36b7c3eda8e228221f1538))
* **ui:** jump from a worker row to its Rex session ([5614e56](https://github.com/ken8203/cairn/commit/5614e56c47427e9a2ae4fcfa5dcfdfbade5f8d2e))
* **ui:** jump from a worker row to its Rex session ([35db16f](https://github.com/ken8203/cairn/commit/35db16f569bcd764c2e00a351ee7b907d99a476f))
* **ui:** show what needs the user first in every view ([afce7d7](https://github.com/ken8203/cairn/commit/afce7d776850a57ae26b091e0a5d87f22ca2fe6b))
* **ui:** wrap long text and worker steps ([82acf8c](https://github.com/ken8203/cairn/commit/82acf8c0187c68f9e35815c64f9da3bf2f28c992))


### Bug Fixes

* **host:** name a worker's trail after its branch ([4d9295b](https://github.com/ken8203/cairn/commit/4d9295ba3609721483015e89bc77c5289debd623))
* **host:** name a worker's trail after its branch ([dd5502c](https://github.com/ken8203/cairn/commit/dd5502c48d596772f9b8c55f8ae14730573cc68b))
* **host:** open a docked Rex panel from an init.lua action ([efc2866](https://github.com/ken8203/cairn/commit/efc2866c2022a9701770800c7e214984fb416d2b))
* **host:** open a docked Rex panel from an init.lua action ([7ceffaa](https://github.com/ken8203/cairn/commit/7ceffaa784337d67341f0379d5bea338edc9ee03))
* **machine:** show the version of a machine whose pool gave its load ([dde00dd](https://github.com/ken8203/cairn/commit/dde00dd372250001b07a7399e36f52cbcaafba44))
* **machine:** show the version of a machine whose pool gave its load ([733d944](https://github.com/ken8203/cairn/commit/733d944657329bde5fa71bafc9c19db66f0d0883))
* **ui:** act on the step a panel row showed ([ad3b74f](https://github.com/ken8203/cairn/commit/ad3b74fbb56fe5a4efe53d868f2a844c627cd765)), closes [#31](https://github.com/ken8203/cairn/issues/31)
* **worker:** end a wait once no worker is underway ([f717ff2](https://github.com/ken8203/cairn/commit/f717ff255074fd0187d33e594dc8fb71b1a7db42))
* **worker:** keep cairn wait from blocking silently or losing outcomes ([3cfe83a](https://github.com/ken8203/cairn/commit/3cfe83aab17dccd83c8ffd7f9bfc716a35854dd1))
* **worker:** put every leading PR of a delivery on the trail ([2693a3c](https://github.com/ken8203/cairn/commit/2693a3cded0153eedc837b814f8ed554743a54e7))
* **worker:** record a wait outcome as reported only once printed ([bdc284b](https://github.com/ken8203/cairn/commit/bdc284b8055dbc6b35b91096c3c0949d5ee0d2e8))
* **worker:** refuse a turn for a worker held at a prompt ([761f56e](https://github.com/ken8203/cairn/commit/761f56ef0e4d046edb09aab7184b1843e076d4c1))
* **worker:** refuse a turn for a worker held at a prompt ([4ff1121](https://github.com/ken8203/cairn/commit/4ff1121c64d2f43c727c18923e9cb250d18dabcf))
* **worker:** refuse reply, followup and collect for another trail's task ([e99d413](https://github.com/ken8203/cairn/commit/e99d413cb1afec479594e72d641562cabac2b4fc))
* **worker:** refuse reply, followup and collect for another trail's task ([7892631](https://github.com/ken8203/cairn/commit/7892631156f5777b6d1d3381877c8e09b7566b80))
* **worker:** refuse to clean a task another trail started ([1756c85](https://github.com/ken8203/cairn/commit/1756c8563a904e2d4bc6fc7db41cc57d927b732e))
* **worker:** refuse to clean a task another trail started ([6f84222](https://github.com/ken8203/cairn/commit/6f84222056c4801df2d6d34c46f305cafd74c063))
* **worker:** report workers that hang or whose host stops answering ([b323bde](https://github.com/ken8203/cairn/commit/b323bdeeac5ff0261871d391de446977a12eef6f))

## 0.1.0 (2026-12-09)


### Features

* **cli:** add cairn version ([044b93b](https://github.com/ken8203/cairn/commit/044b93ba2ada908811a1389aca1a9de8f90b7122))


### Bug Fixes

* **release:** start at v0.1.0 ([8db3425](https://github.com/ken8203/cairn/commit/8db342581950cdda9b62ff1fb923bbf35d4c1fba))
* **release:** start at v0.1.0 ([b2286e8](https://github.com/ken8203/cairn/commit/b2286e81702d43b60b75cd7a9b8ca64aa2ec2cdd))

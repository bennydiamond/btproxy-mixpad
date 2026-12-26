# btproxy for OpenMixPad

This is a modified fork of [btproxy](https://github.com/yuzi-co/btproxy) (MIT, see [LICENSE](LICENSE)), used as the
Home Assistant Bluetooth proxy of [OpenMixPad](https://github.com/bennydiamond/mixpad_rea), open firmware for the
Orvibo MixPad D1 (Rockchip RK3326, Linux 4.4, RTL8723DS).

The design that owns these changes is OpenMixPad's `docs/architecture/ha_bluetooth_proxy_design.md` (§4.2).

## Branches

| Branch | Holds |
| :--- | :--- |
| `master` | Upstream's `master`, unchanged |
| `fix/kernel-4.4-unknown-mgmt-command` | Only the fallback to active scanning on Linux before 4.6, ready to offer upstream |
| `mixpad` | OpenMixPad's version: the fix branches merged, our own changes, the vendored Go modules. OpenMixPad's submodule follows this branch |

Upstream releases reach `mixpad` through `master`. A change useful upstream gets its own branch from upstream's
`master` and is merged into `mixpad`; changes for OpenMixPad alone live only in `mixpad`.

## Building

`Makefile.mixpad` is how OpenMixPad builds and tests this fork; OpenMixPad's own build calls it inside its
container. The modules are vendored, so neither target needs a network:

```sh
make -f Makefile.mixpad build OUT=dist/btproxy   # linux/arm64, static, version 0.12.0-beta1-mixpad+<commit>
make -f Makefile.mixpad test                     # gofmt, go vet and upstream's tests that need no cgo or radio
```

When merging a newer upstream release, raise `UPSTREAM_VERSION` in `Makefile.mixpad`.

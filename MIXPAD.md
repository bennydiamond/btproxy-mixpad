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

The modules are vendored; the build needs no network:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -mod=vendor -trimpath -ldflags "-s -w" ./cmd/btproxy
```

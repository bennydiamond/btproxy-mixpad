# Sharing a bond between Linux and Windows

On a PC that boots both Linux and Windows, both systems use the same Bluetooth adapter, so a device sees one
address. When the device pairs under one system, it stores a new key for that address. The other system still holds
the old key, and the device drops it.

On Windows this shows up as `connect failed ... link lost while connecting`, or a connect followed by
`gatt request failed ... err="device unreachable"` on the first notification request: enabling notifications writes a
descriptor that needs an encrypted link. btproxy logs a warning when a device Windows holds a bond for fails like this.
On Linux it shows up as encryption or authentication failures.

The fix is to copy the newer key to the other system. After that both systems share one key, until the device is
paired again on either side.

## What to copy

A bond made by a central (the PC) holds a long term key with its EDIV and Rand values, plus the device's identity
resolving key (IRK). For a device with a static or public address the IRK does not matter for connecting, so only
the long term key has to match.

| | Windows registry | BlueZ `info` file | btproxy kernel backend |
|---|---|---|---|
| Where | `HKLM\SYSTEM\CurrentControlSet\Services\BTHPORT\Parameters\Keys\<adapter>\<device>` | `/var/lib/bluetooth/<adapter>/<device>/info` | `-bond-dir` (`/var/lib/btproxy` under the systemd unit), `bonds-<adapter>.json`, `ltks` |
| Key | `LTK`, 16 bytes | `[LongTermKey]` `Key=`, 32 hex digits | bytes 20-35 |
| EDIV | `EDIV`, DWORD | `EDiv=`, decimal | bytes 10-11, little-endian |
| Rand | `ERand`, QWORD | `Rand=`, decimal | bytes 12-19, little-endian |
| Key size | `KeyLength`, DWORD (16) | `EncSize=` | byte 9 |

Addresses in the registry are lower-case hex without colons (`bc6ee2cdd1c8`); BlueZ uses upper case with colons.
The key bytes are in the same order in all three: copy the 32 hex digits as they are.

BlueZ also writes `[PeripheralLongTermKey]` (and the older `[SlaveLongTermKey]`): that key is for when the device
connects to the PC as central, which Windows does not use here. Copy `[LongTermKey]`. A kernel backend entry is a
Linux `mgmt_ltk_info`: address (6 bytes, little-endian), address type, key type, central flag, key size, EDIV, Rand,
key. Copy the entry for the device whose central flag (byte 8) is 1.

To compare without copying, look at the EDIV on both sides: different values mean different keys.

## Linux to Windows

Use this when the device was last paired under Linux.

1. On Linux, copy the device's `info` file (or the bond JSON) to a partition Windows can read. Windows cannot read
   ext4 or btrfs itself, and `wsl --mount` refuses the disk Windows booted from.
2. Boot Windows. The device must be paired in Windows already (it shows under Bluetooth devices); if it is not, pair
   it once from Windows first so the registry key exists, then put the Linux key over it.
3. Write the values with a `.reg` file. The `Keys` tree is readable and writable only by SYSTEM, not by
   administrators, so import it from a task that runs as SYSTEM. In an elevated PowerShell 7, with the device
   F4:24:A2:06:A9:47 on adapter BC:6E:E2:CD:D1:C8, and the values taken from `info`:

   ```powershell
   $ltk  = '0123456789ABCDEF0123456789ABCDEF'   # [LongTermKey] Key=
   $ediv = 44795                                # EDiv=
   $rand = [uint64]'17705694930088840214'       # Rand=
   $size = 16                                   # EncSize=
   $hex  = { param($b) ($b | ForEach-Object { '{0:x2}' -f $_ }) -join ',' }
   $reg  = "$env:TEMP\bond.reg"
   @"
   Windows Registry Editor Version 5.00

   [HKEY_LOCAL_MACHINE\SYSTEM\CurrentControlSet\Services\BTHPORT\Parameters\Keys\bc6ee2cdd1c8\f424a206a947]
   "LTK"=hex:$(& $hex ([Convert]::FromHexString($ltk)))
   "KeyLength"=dword:$('{0:x8}' -f $size)
   "ERand"=hex(b):$(& $hex ([BitConverter]::GetBytes($rand)))
   "EDIV"=dword:$('{0:x8}' -f $ediv)
   "@ | Set-Content $reg -Encoding Unicode
   Register-ScheduledTask bond-import -User SYSTEM -Force `
     -Action (New-ScheduledTaskAction -Execute reg.exe -Argument "import `"$reg`"") | Out-Null
   Start-ScheduledTask bond-import; Start-Sleep 3; Unregister-ScheduledTask bond-import -Confirm:$false
   Remove-Item $reg
   ```

   Export the key first if you want to keep the old values: the same kind of task running
   `reg export "HKLM\...\Keys\bc6ee2cdd1c8" <file>`.
4. Restart the Bluetooth adapter, which is when Windows loads the keys: `pnputil /restart-device "<instance id>"`
   with the adapter's instance ID from `Get-PnpDevice -Class Bluetooth` (the `USB\...` or `PCI\...` entry), or
   disable and enable it in Device Manager, or reboot. Restarting the Bluetooth Support Service (`bthserv`) is
   not enough, and can hang; do not kill its process, which it shares with other services.

## Windows to Linux

Use this when the device was last paired under Windows.

1. On Windows, export the key as SYSTEM, as in step 3 above but with `reg export`, and save the file to a partition
   Linux can read.
2. Boot Linux. In the `.reg` file, `LTK` is the key, `EDIV` the EDIV, `ERand` the Rand as 8 little-endian bytes, and
   `KeyLength` the key size.
3. For BlueZ: stop `bluetoothd` (it rewrites `info` on exit), set `Key=`, `EDiv=`, `Rand=` (decimal) and `EncSize=`
   under `[LongTermKey]` in the device's `info` file, and start it again. The
   [bt-dualboot](https://github.com/x2es/bt-dualboot) tool does this from Linux, reading the Windows registry
   directly.
4. For the kernel backend: stop btproxy, replace the device's central entry in `ltks` (central flag 1) with one built
   from the same values in the layout above, and start btproxy.

## Avoiding it

Pair each device under one system only, and copy the key to the other right after. Pairing again on either side,
including from Home Assistant, starts the mismatch over.

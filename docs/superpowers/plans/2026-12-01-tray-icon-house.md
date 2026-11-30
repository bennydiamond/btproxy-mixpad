# Tray icon: house with Bluetooth rune

**Goal:** Replace the Windows tray icon (a white Bluetooth rune on a blue disc) with a filled blue house carrying a large white rune, so it looks at home next to Home Assistant while still saying Bluetooth.

**How it is built:** `cmd/btproxy/gen_icon.go` (build tag `ignore`, run by `go generate` from `tray_windows.go`) draws the icon with 8x8 supersampling and writes `cmd/btproxy/btproxy.ico`: PNG-compressed images at 16, 24 and 32 px. The tray embeds that file. Only the drawing changes.

## Design

- Colour `#1565c0` (unchanged), rune white, transparent outside the house.
- House in the unit square: walls from x 0.06 to 0.94, roof apex at y 0.02, eaves at y 0.42, bottom at y 0.98, bottom corners rounded with radius 0.10.
- Rune: the existing strokes, scaled into a box of size 0.84 centred at (0.5, 0.56), so its top reaches well into the roof. Stroke width `max(0.085, 1.3/(n*0.84))` in rune units, which keeps strokes at least 1.3 px wide.
- Not Home Assistant's circuit motif or its blue, so the icon does not pass for an official Home Assistant app.
- Chosen from side-by-side renders at 16, 24 and 32 px on dark and light taskbars: a disc, a filled house, a lighter blue house and a tile with a house outline, then rune sizes and heights.

## Things to watch

- Legibility at 16 px: the rune must read as a rune, not a blob.
- Light taskbars: the roof edge must stay visible against light grey.
- `TestPickIcon` must still find the 16, 24 and 32 px PNGs in the new file.

## Steps

- [x] In `gen_icon.go`: add the house constants and `inHouse(px, py float64) bool`; add `runeSize` and `runeY`; in `draw`, test samples with `inHouse` instead of the disc, map each sample into the rune box as `((px-0.5)/runeSize+0.5, (py-runeY)/runeSize+0.5)`, and compute the stroke width as above (it was `1.4/n` on the disc). Update the header comment.
- [x] Regenerate: in `cmd/btproxy`, `go run gen_icon.go`. The three images are 16, 24 and 32 px.
- [x] `GOOS=windows go vet ./cmd/btproxy/` and `GOOS=windows go test ./cmd/btproxy/` pass.
- [x] Check by eye: extract the PNGs from `btproxy.ico`, and run a `-H windowsgui` build as the tray on Windows 11 to see the icon in the taskbar.

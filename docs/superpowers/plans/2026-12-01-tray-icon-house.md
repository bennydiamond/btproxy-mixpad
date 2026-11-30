# Tray icon: house with Bluetooth rune, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the tray icon (white Bluetooth rune on a blue disc) with a filled blue house carrying the white rune, design A2.

**Architecture:** `cmd/btproxy/gen_icon.go` (build tag `ignore`, run by `go generate` from `tray_windows.go`) draws the icon with 8x8 supersampling and writes `btproxy.ico` (PNG-compressed 16, 24, 32 px). The tray embeds that file. Only the drawing changes.

**Tech Stack:** Go standard library (`image`, `image/png`).

**Spec:** the short design approved in chat on 2026-12-01 (house shape, `#1565c0`, rune size 0.62 centred at y 0.58, no HA circuit motif or HA blue, one PR, design in the PR description).

## Global Constraints

- Colour `#1565c0` (unchanged), rune white, transparent outside the house.
- House in the unit square: left 0.06, right 0.94, roof apex y 0.02, eaves y 0.42, bottom y 0.98, bottom corners rounded with radius 0.10.
- Rune: the existing `strokes`, scaled into a box of size 0.62 centred at (0.5, 0.58), stroke width `max(0.085, 1.3/(n*0.62))` in rune units (at least 1.3 px).
- Sizes stay 16, 24, 32; file stays `cmd/btproxy/btproxy.ico`.

## Review Focus

- 16 px legibility: the rune must stay a readable rune at 16 px, not a blob. Checked by eye on the real taskbar (Task 1, Step 4).
- Light taskbar: a dark blue house must not lose its roof edge against light grey. Checked by eye in light mode.
- `TestPickIcon` still finds 16/24/32 px PNGs in the new file (Step 3).

---

### Task 1: Draw the house icon

**Files:**
- Modify: `cmd/btproxy/gen_icon.go` (header comment; `draw`; add `inHouse`)
- Regenerate: `cmd/btproxy/btproxy.ico`
- Test: `cmd/btproxy/platform_windows_test.go` (`TestPickIcon`, unchanged)

**Interfaces:**
- Produces: `func inHouse(px, py float64) bool` (house geometry above); `draw(n int) image.Image` keeps its signature.

- [ ] **Step 1:** In `gen_icon.go`, replace the disc test in `draw` with `inHouse`, and map each sample to the rune box `((px-0.5)/0.62+0.5, (py-0.58)/0.62+0.5)` before `segDist`. Update the header comment to "a white Bluetooth rune on a blue house".
- [ ] **Step 2:** Regenerate: `cd cmd/btproxy && GOOS=windows go generate` (or `go run gen_icon.go`). Expected: `btproxy.ico` changes, the three images are 16, 24 and 32 px.
- [ ] **Step 3:** `GOOS=windows go test -run TestPickIcon ./cmd/btproxy/` and `GOOS=windows go vet ./cmd/btproxy/`. Expected: PASS.
- [ ] **Step 4:** Extract the three PNGs from `btproxy.ico` and compare them with the approved A2 preview images; they should match pixel for pixel, since the drawing code is the same. Then see it in the real taskbar: build the `-H windowsgui` binary and swap it in for the tray on Terra (the user's machine, which runs the tray as the service controller).
- [ ] **Step 5:** Commit as yuzi-co with the noreply email, no Claude trailers; PR with the design in its description.
